package httpserver

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"newpress.local/newpress/internal/aieditor"
	"newpress.local/newpress/internal/aijobs"
	"newpress.local/newpress/internal/auth"
	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/site"
)

var proCommentModulePasswordHash = sync.OnceValues(func() (string, error) {
	return auth.HashPassword("Comment worker fixture password.")
})

// These are background-worker tests. Use the real queue, plugin, auth, settings
// and comment implementations without rendering themes or authenticating a
// browser for every case; neither operation belongs to the worker execution.
func newProCommentModuleWorker(t *testing.T) (*Server, *comment.FileStore, auth.Principal) {
	t.Helper()
	hash, err := proCommentModulePasswordHash()
	if err != nil {
		t.Fatal(err)
	}
	administrators, err := auth.New(auth.Config{Username: "comment-worker", PasswordHash: hash})
	if err != nil {
		t.Fatal(err)
	}
	settings, err := site.NewManager("", site.DefaultSettings("Worker fixture", "Module cancellation"))
	if err != nil {
		t.Fatal(err)
	}
	comments, err := comment.NewFileStore("", false)
	if err != nil {
		t.Fatal(err)
	}
	connections, err := aieditor.NewSettingsStore("")
	if err != nil {
		t.Fatal(err)
	}
	plugins := plugin.NewManager(t.TempDir())
	s := &Server{repository: content.NewMemoryRepository(false), comments: comments, siteSettings: settings, auth: administrators, plugins: plugins, aiJobs: aijobs.New(plugins), aiSettings: connections}
	s.aiTelemetry, err = aieditor.NewTelemetryStore("", func() aieditor.TelemetryConfig { return connections.Operations() })
	if err != nil {
		t.Fatal(err)
	}
	return s, comments, auth.Principal{Username: administrators.Username()}
}

func proCommentModuleChange(s *Server, change string) error {
	current := s.siteSettings.Snapshot()
	if current.Settings.Modules == nil {
		current.Settings.Modules = map[string]bool{}
	}
	id := "comments"
	if change == "unrelated" {
		id = "analytics"
	}
	current.Settings.Modules[id] = false
	if _, fields, err := s.siteSettings.Save(current.Revision, current.Settings); err != nil || len(fields) != 0 {
		return fmt.Errorf("disable fixture module: %v %v", fields, err)
	}
	if change == "restarted" {
		current = s.siteSettings.Snapshot()
		current.Settings.Modules["comments"] = true
		if _, fields, err := s.siteSettings.Save(current.Revision, current.Settings); err != nil || len(fields) != 0 {
			return fmt.Errorf("restart fixture module: %v %v", fields, err)
		}
	}
	return nil
}

// Observe completion of the first attempt, including a future scheduled reply.
// No test needs to wait for the queue's 15-second ticker or a real provider.
func proCommentAttempt(s *Server, timeout time.Duration) (aijobs.Job, bool, error) {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		state, err := s.aiJobs.Snapshot()
		if err != nil {
			return aijobs.Job{}, false, err
		}
		if len(state.Jobs) != 1 {
			return aijobs.Job{}, false, fmt.Errorf("expected one fixture job, got %d", len(state.Jobs))
		}
		job := state.Jobs[0]
		if job.Terminal() || job.Status == "queued" && job.Version >= 3 && job.Due.After(time.Now()) {
			return job, true, nil
		}
		select {
		case <-deadline.C:
			return job, false, nil
		case <-ticker.C:
		}
	}
}

func TestProDiscussionModuleRevocation(t *testing.T) {
	for _, operation := range []string{"approve", "spam", "reply", "interact", "random"} {
		for _, change := range []string{"disabled", "restarted", "unrelated"} {
			for _, boundary := range []string{"completed-result", "waiting-headers"} {
				t.Run(operation+"/"+change+"/"+boundary, func(t *testing.T) {
					s, store, actor := newProCommentModuleWorker(t)
					enableWritingFixture(t, s)
					s.repository = content.NewMemoryRepository(false)
					post, err := s.repository.Create(t.Context(), content.PostInput{Type: "post", Status: "publish", Title: "Comment module boundary", Slug: "comment-module-boundary", ContentSource: "Public fixture article.", CommentStatus: content.CommentOpen})
					if err != nil {
						t.Fatal(err)
					}
					initial := comment.Comment{}
					if operation == "approve" || operation == "spam" || operation == "reply" {
						status := comment.StatusPending
						if operation == "reply" {
							status = comment.StatusApproved
						}
						initial, err = store.Create(t.Context(), comment.CreateInput{PostID: post.ID, AuthorName: "Fixture commenter", AuthorEmail: "commenter@example.test", ContentSource: "A fixture question.", Status: status})
						if err != nil {
							t.Fatal(err)
						}
					}
					job := aijobs.Job{UserID: actor.UserID, Author: actor.Username, Provider: "writer", Model: "writer-model", Language: "zh-CN", PostType: "post", Topic: "Comment module boundary", Work: aijobs.WorkSpec{Kind: "comment", Key: "comment-module-boundary", PostID: post.ID, PostVersion: post.Version, CommentID: initial.ID, CommentVersion: initial.Version, Rules: aijobs.Rules{DelayMinutes: 30}}}
					output := "A generated discussion response."
					switch operation {
					case "approve", "spam":
						job.Work.Rules.Moderate = true
						decision := comment.StatusApproved
						if operation == "spam" {
							decision = comment.StatusSpam
						}
						output = fmt.Sprintf("{\"decision\":\"%s\",\"reply\":\"\"}", decision)
					case "reply":
						job.Work.Rules.Reply = true
						output = "{\"decision\":\"approved\",\"reply\":\"A generated reply.\"}"
					default:
						job.Work.Kind = operation
					}
					started, release := make(chan struct{}), make(chan struct{})
					var once sync.Once
					unblock := func() { once.Do(func() { close(release) }) }
					transition := make(chan error, 1)
					var calls atomic.Int32
					s.aiClient = &aieditor.Client{HTTP: &http.Client{Transport: aiRoundTripper(func(request *http.Request) (*http.Response, error) {
						if calls.Add(1) == 1 {
							close(started)
						}
						if boundary == "completed-result" {
							transition <- proCommentModuleChange(s, change)
						} else {
							select {
							case <-request.Context().Done():
								return nil, request.Context().Err()
							case <-release:
							}
						}
						return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": {"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(aiFrame(output, "stop") + "data: [DONE]\n\n"))}, nil
					})}}
					state, err := s.aiJobs.Snapshot()
					if err != nil {
						t.Fatal(err)
					}
					if err := s.aiJobs.AddWork(state.Epoch, []aijobs.Job{job}, time.Now()); err != nil {
						t.Fatal(err)
					}
					workerContext, cancel := context.WithCancel(t.Context())
					workerDone := make(chan struct{})
					go func() { defer close(workerDone); s.RunAIWritingQueue(workerContext) }()
					t.Cleanup(func() {
						unblock()
						cancel()
						select {
						case <-workerDone:
						case <-time.After(5 * time.Second):
							t.Error("fixture worker did not stop")
						}
					})
					select {
					case <-started:
					case <-time.After(5 * time.Second):
						t.Fatal("fixture provider did not start")
					}
					if boundary == "waiting-headers" {
						if err := proCommentModuleChange(s, change); err != nil {
							t.Fatal(err)
						}
						if change == "unrelated" {
							unblock()
						}
					}
					completionTimeout := 5 * time.Second
					if boundary == "waiting-headers" && change != "unrelated" {
						completionTimeout = 500 * time.Millisecond
					}
					done, finished, err := proCommentAttempt(s, completionTimeout)
					if err != nil {
						t.Fatal(err)
					}
					if !finished {
						t.Error("comment job retained after module revocation")
						unblock()
						done, finished, err = proCommentAttempt(s, 3*time.Second)
						if err != nil || !finished {
							t.Fatal("fixture job did not finish after release", finished, err)
						}
					}
					cancel()
					<-workerDone
					if boundary == "completed-result" {
						select {
						case err := <-transition:
							if err != nil {
								t.Fatal(err)
							}
						default:
							t.Fatal("fixture transition missing")
						}
					}
					if calls.Load() != 1 || !s.moduleEnabled("ai") {
						t.Fatal("unexpected provider calls or AI module state", calls.Load())
					}
					if initial.ID != 0 {
						current, err := store.Get(t.Context(), initial.ID)
						if err != nil {
							t.Fatal(err)
						}
						wantStatus, wantVersion := initial.Status, initial.Version
						if change == "unrelated" && operation != "reply" {
							wantStatus, wantVersion = comment.StatusApproved, initial.Version+1
							if operation == "spam" {
								wantStatus = comment.StatusSpam
							}
						}
						if current.Status != wantStatus || current.Version != wantVersion {
							t.Error("revoked comment job changed moderation", current.Status, current.Version, wantStatus, wantVersion)
						}
					}
					items, _, err := store.ListApproved(t.Context(), post.ID, 20, 0)
					if err != nil {
						t.Fatal(err)
					}
					wantApproved := 0
					if operation == "reply" || change == "unrelated" && (operation == "approve" || operation == "interact" || operation == "random") {
						wantApproved = 1
					}
					if len(items) != wantApproved {
						t.Error("unexpected public comments after module transition", len(items), wantApproved)
					}
					if change != "unrelated" {
						if done.Status != "interrupted" || done.Work.Destination != "" {
							t.Error("revoked generation completed or advanced", done.Status, done.Work.Kind, done.Work.Destination)
						}
					} else if operation == "reply" {
						if done.Status != "queued" || done.Work.Kind != "release" || !done.Due.After(time.Now().Add(29*time.Minute)) {
							t.Error("unrelated change interrupted the scheduled reply", done.Status, done.Work.Kind)
						}
					} else if done.Status != "succeeded" {
						t.Error("unrelated change interrupted a valid comment job", done.Status, done.Problem)
					}
				})
			}
		}
	}
}

type proCommentModuleContent struct {
	content.Repository
	afterGet func()
}

func (r *proCommentModuleContent) GetByID(ctx context.Context, id int64) (content.Post, error) {
	post, err := r.Repository.GetByID(ctx, id)
	if r.afterGet != nil {
		r.afterGet()
	}
	return post, err
}

type proCommentModuleStore struct {
	comment.Store
	afterGet func()
}

func (s *proCommentModuleStore) Get(ctx context.Context, id int64) (comment.Comment, error) {
	item, err := s.Store.Get(ctx, id)
	if s.afterGet != nil {
		s.afterGet()
	}
	return item, err
}

func TestProDiscussionModuleReleaseBoundary(t *testing.T) {
	for _, boundary := range []string{"article-read", "parent-read"} {
		for _, change := range []string{"disabled", "restarted", "unrelated"} {
			t.Run(boundary+"/"+change, func(t *testing.T) {
				s, store, actor := newProCommentModuleWorker(t)
				enableWritingFixture(t, s)
				repository := content.NewMemoryRepository(false)
				post, err := repository.Create(t.Context(), content.PostInput{Type: "post", Status: "publish", Title: "Release boundary", Slug: "release-boundary", CommentStatus: content.CommentOpen})
				if err != nil {
					t.Fatal(err)
				}
				parent, err := store.Create(t.Context(), comment.CreateInput{PostID: post.ID, AuthorName: "Fixture parent", AuthorEmail: "parent@example.test", ContentSource: "Original question.", Status: comment.StatusApproved})
				if err != nil {
					t.Fatal(err)
				}
				var reads atomic.Int32
				transition := make(chan error, 1)
				afterGet := func() {
					// The first read admits the job; the second occurs inside
					// Commit, after its initial cancellation and module checks.
					if reads.Add(1) == 2 {
						transition <- proCommentModuleChange(s, change)
					}
				}
				s.repository = repository
				if boundary == "article-read" {
					s.repository = &proCommentModuleContent{Repository: repository, afterGet: afterGet}
				} else {
					s.comments = &proCommentModuleStore{Store: store, afterGet: afterGet}
				}
				var calls atomic.Int32
				setAIResponse(s, 200, "text/event-stream", "", func(*http.Request) { calls.Add(1) })
				state, err := s.aiJobs.Snapshot()
				if err != nil {
					t.Fatal(err)
				}
				job := aijobs.Job{UserID: actor.UserID, Author: actor.Username, Topic: "Release boundary", Work: aijobs.WorkSpec{Kind: "release", Key: "release-module-boundary", PostID: post.ID, PostVersion: post.Version, CommentID: parent.ID, CommentVersion: parent.Version, Destination: "Previously generated fixture reply."}}
				if err := s.aiJobs.AddWork(state.Epoch, []aijobs.Job{job}, time.Now()); err != nil {
					t.Fatal(err)
				}
				workerContext, cancel := context.WithCancel(t.Context())
				workerDone := make(chan struct{})
				go func() { defer close(workerDone); s.RunAIWritingQueue(workerContext) }()
				t.Cleanup(func() { cancel(); <-workerDone })
				done, finished, err := proCommentAttempt(s, 5*time.Second)
				if err != nil || !finished {
					t.Fatal("release fixture did not finish", finished, err)
				}
				cancel()
				<-workerDone
				select {
				case err := <-transition:
					if err != nil {
						t.Fatal(err)
					}
				default:
					t.Fatal("release did not reach the selected read boundary")
				}
				if calls.Load() != 0 {
					t.Error("scheduled release called a model")
				}
				items, total, err := store.ListApproved(t.Context(), post.ID, 20, 0)
				if err != nil {
					t.Fatal(err)
				}
				want, status := 1, "interrupted"
				if change == "unrelated" {
					want, status = 2, "succeeded"
				}
				if len(items) != want || total != want || done.Status != status {
					t.Error("release crossed revoked comment generation", len(items), total, done.Status, want, status)
				}
			})
		}
	}
}

func TestProDiscussionModuleFreshGeneration(t *testing.T) {
	for _, operation := range []string{"moderate", "interact"} {
		t.Run(operation, func(t *testing.T) {
			s, store, actor := newProCommentModuleWorker(t)
			enableWritingFixture(t, s)
			s.repository = content.NewMemoryRepository(false)
			post, err := s.repository.Create(t.Context(), content.PostInput{Type: "post", Status: "publish", Title: "Fresh comment generation", Slug: "fresh-comment-generation", CommentStatus: content.CommentOpen})
			if err != nil {
				t.Fatal(err)
			}
			job := aijobs.Job{UserID: actor.UserID, Author: actor.Username, Provider: "writer", Model: "writer-model", Language: "zh-CN", Topic: "Fresh comment generation", Work: aijobs.WorkSpec{Kind: "interact", Key: "fresh-comment-generation", PostID: post.ID, PostVersion: post.Version}}
			output := "An authorized new discussion."
			var initial comment.Comment
			if operation == "moderate" {
				initial, err = store.Create(t.Context(), comment.CreateInput{PostID: post.ID, AuthorName: "Fixture commenter", AuthorEmail: "commenter@example.test", ContentSource: "A pending question.", Status: comment.StatusPending})
				if err != nil {
					t.Fatal(err)
				}
				job.Work.Kind, job.Work.CommentID, job.Work.CommentVersion = "comment", initial.ID, initial.Version
				job.Work.Rules.Moderate = true
				output = "{\"decision\":\"approved\",\"reply\":\"\"}"
			}
			old, enabled := s.siteSettings.ModuleContext("comments")
			if !enabled {
				t.Fatal("fixture comments disabled")
			}
			transition := make(chan error, 1)
			var calls atomic.Int32
			setAIResponse(s, 200, "text/event-stream", aiFrame(output, "stop")+"data: [DONE]\n\n", func(*http.Request) {
				if calls.Add(1) == 1 {
					transition <- proCommentModuleChange(s, "disabled")
				}
			})
			state, err := s.aiJobs.Snapshot()
			if err != nil {
				t.Fatal(err)
			}
			if err := s.aiJobs.AddWork(state.Epoch, []aijobs.Job{job}, time.Now()); err != nil {
				t.Fatal(err)
			}
			workerContext, cancel := context.WithCancel(t.Context())
			workerDone := make(chan struct{})
			go func() { defer close(workerDone); s.RunAIWritingQueue(workerContext) }()
			t.Cleanup(func() { cancel(); <-workerDone })
			first, finished, err := proCommentAttempt(s, 5*time.Second)
			if err != nil || !finished {
				t.Fatal("first attempt did not finish", finished, err)
			}
			if err := <-transition; err != nil {
				t.Fatal(err)
			}
			if first.Status != "interrupted" || old.Err() == nil {
				t.Fatal("first generation was not interrupted", first.Status, old.Err())
			}
			current := s.siteSettings.Snapshot()
			current.Settings.Modules["comments"] = true
			if _, fields, err := s.siteSettings.Save(current.Revision, current.Settings); err != nil || len(fields) != 0 {
				t.Fatal(fields, err)
			}
			fresh, enabled := s.siteSettings.ModuleContext("comments")
			if !enabled || fresh == old || fresh.Err() != nil || old.Err() == nil {
				t.Fatal("reenable did not create an independent generation")
			}
			if err := s.aiJobs.Action(state.Epoch, first.ID, first.Version, "retry", time.Now()); err != nil {
				t.Fatal(err)
			}
			second := waitForTerminalProJob(t, s)
			cancel()
			<-workerDone
			items, total, err := store.ListApproved(t.Context(), post.ID, 20, 0)
			if err != nil || second.Status != "succeeded" || len(items) != 1 || total != 1 || calls.Load() != 2 || old.Err() == nil || fresh.Err() != nil {
				t.Fatal("fresh generation did not complete exactly once", second.Status, len(items), total, calls.Load(), err)
			}
		})
	}
}
