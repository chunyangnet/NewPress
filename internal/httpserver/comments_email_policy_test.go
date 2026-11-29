package httpserver

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/comment"
	"newpress.local/newpress/internal/content"
)

func TestCommentAccountEmailPolicy(t *testing.T) {
	s, handler, users, repository, ownerCookie, owner := newPersistentAdminTestServer(t)
	member, memberCookie, _ := createAndLoginTestUser(t, users, owner, "no-email-reader", "", "无邮箱读者", "subscriber")
	_, emailCookie, _ := createAndLoginTestUser(t, users, owner, "email-reader", "reader@example.test", "有邮箱读者", "subscriber")
	post, err := repository.Create(t.Context(), content.PostInput{Title: "表情评论", Slug: "comment-email-policy", AuthorID: owner.UserID, Status: content.StatusPublish, PublishedAt: time.Now().Add(-time.Hour), CommentStatus: content.CommentOpen})
	if err != nil {
		t.Fatal(err)
	}
	article := "https://example.test/posts/" + post.Slug
	apiURL := "https://example.test/api/v1/posts/" + post.Slug + "/comments"
	formToken := s.commentGuard.formToken(post.ID, time.Now())
	const emojiContent = "[得意][笑哭][点赞]"
	var retryBody string
	const retryKey = "account-without-email-retry"
	page := serveContentAPI(handler, ownerCookie, http.MethodGet, "https://example.test/admin/settings/", "", nil)
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `name="comments_allow_account_without_email"`) || !strings.Contains(page.Body.String(), "允许无邮箱账号评论") {
		t.Fatal("admin switch is missing", page.Code)
	}
	if s.siteSettings.Snapshot().Settings.Discussion.AllowAccountWithoutEmail {
		t.Fatal("switch defaults to enabled")
	}
	for _, enabled := range []bool{false, true, false} {
		settings := siteSettingsForm(s.siteSettings.Snapshot(), owner.CSRFToken)
		settings.Set("comment_rate_limit", "20")
		settings.Del("comments_allow_account_without_email")
		if enabled {
			settings.Set("comments_allow_account_without_email", "true")
		}
		saved := serveContentForm(handler, ownerCookie, "https://example.test/admin/settings/", "https://example.test", settings)
		if saved.Code != http.StatusSeeOther || s.siteSettings.Snapshot().Settings.Discussion.AllowAccountWithoutEmail != enabled {
			t.Fatal("could not save switch", saved.Code)
		}
		for _, identity := range []struct {
			name     string
			cookie   *http.Cookie
			email    string
			accepted bool
		}{
			{"account-without-email", memberCookie, "forged@example.test", enabled},
			{"account-with-email", emailCookie, "", true},
			{"guest-with-email", nil, "guest@example.test", true},
			{"guest-without-email", nil, "", false},
		} {
			for _, asJSON := range []bool{false, true} {
				t.Run(fmt.Sprintf("enabled=%t/%s/json=%t", enabled, identity.name, asJSON), func(t *testing.T) {
					body := url.Values{"form_token": {formToken}, "parent_id": {"0"}, "author_name": {"提交者"}, "email": {identity.email}, "content": {emojiContent}, "website": {""}}.Encode()
					endpoint, contentType := article+"/comments", "application/x-www-form-urlencoded"
					if asJSON {
						payload, err := json.Marshal(publicCommentCreateAPIRequest{FormToken: formToken, AuthorName: "提交者", Email: identity.email, Content: emojiContent})
						if err != nil {
							t.Fatal(err)
						}
						endpoint, contentType, body = apiURL, "application/json", string(payload)
					}
					headers := map[string]string{"Origin": "https://example.test", "Content-Type": contentType}
					if asJSON && enabled && identity.cookie == memberCookie {
						headers["Idempotency-Key"] = retryKey
						retryBody = body
					}
					response := serveContentAPI(handler, identity.cookie, http.MethodPost, endpoint, body, headers)
					want := http.StatusUnprocessableEntity
					if identity.accepted {
						want = http.StatusSeeOther
						if asJSON {
							want = http.StatusAccepted
						}
					}
					if response.Code != want {
						t.Fatalf("status=%d want=%d body=%s", response.Code, want, response.Body.String())
					}
					if identity.cookie == memberCookie && !enabled {
						if !strings.Contains(response.Body.String(), "请先在个人中心填写邮箱后再发表评论") || strings.Contains(response.Body.String(), "请检查标记字段后再提交") {
							t.Fatal("account email error must be visible and actionable")
						}
						if !asJSON && !strings.Contains(response.Body.String(), emojiContent) {
							t.Fatal("rejected draft was lost")
						}
					}
				})
			}
		}
	}
	replayed := serveContentAPI(handler, memberCookie, http.MethodPost, apiURL, retryBody, map[string]string{"Origin": "https://example.test", "Content-Type": "application/json", "Idempotency-Key": retryKey})
	if replayed.Code != http.StatusOK || replayed.Header().Get("Idempotency-Replayed") != "true" {
		t.Fatal("policy change must not prevent confirming an accepted submission", replayed.Code, replayed.Body.String())
	}
	own, err := s.comments.ListAdmin(t.Context(), comment.Query{UserID: member.ID, OwnOnly: true})
	if err != nil || own.Total != 2 {
		t.Fatal("unexpected persisted account comments", own.Total, err)
	}
	for _, item := range own.Items {
		if item.UserID != member.ID || item.AuthorName != member.DisplayName || item.AuthorEmail != "" || item.ContentSource != emojiContent {
			t.Fatal("account identity or submitted text changed", item)
		}
	}

	// Closing the switch only changes new submissions. Previously accepted
	// account comments remain editable and their email-less revisions restore.
	item := own.Items[0]
	editURL := "https://example.test/admin/comments/" + strconv.FormatInt(item.ID, 10) + "/edit/"
	page = serveContentAPI(handler, ownerCookie, http.MethodGet, editURL, "", nil)
	emailInput := regexp.MustCompile(`<input[^>]*name="author_email"[^>]*>`).FindString(page.Body.String())
	if page.Code != http.StatusOK || emailInput == "" || strings.Contains(emailInput, "required") {
		t.Fatal("account editor still requires email", page.Code, emailInput)
	}
	edit := commentEditorEditValues(owner.CSRFToken, item.Version, item.AuthorName, "", "已编辑的无邮箱评论", item.Status)
	response := serveCommentEditorForm(handler, ownerCookie, http.MethodPost, editURL, edit, "https://example.test")
	if response.Code != http.StatusSeeOther {
		t.Fatal("HTML editor rejected account comment", response.Code)
	}
	item, err = s.comments.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`{"version":%d,"author_name":%q,"author_email":"","content_source":"API 编辑无邮箱评论"}`, item.Version, item.AuthorName)
	response = serveContentAPI(handler, ownerCookie, http.MethodPut, "https://example.test/api/v1/admin/comments/"+strconv.FormatInt(item.ID, 10), body, authenticatedAPIHeaders(owner))
	if response.Code != http.StatusOK {
		t.Fatal("API editor rejected account comment", response.Code, response.Body.String())
	}
	item, err = s.comments.Get(t.Context(), item.ID)
	if err != nil {
		t.Fatal(err)
	}
	restoreURL := "https://example.test/admin/comments/" + strconv.FormatInt(item.ID, 10) + "/revisions/1/restore/"
	response = serveCommentEditorForm(handler, ownerCookie, http.MethodPost, restoreURL, commentEditorRestoreValues(owner.CSRFToken, item.Version, item.Status), "https://example.test")
	if response.Code != http.StatusSeeOther {
		t.Fatal("restore rejected account comment", response.Code)
	}
	restored, err := s.comments.Get(t.Context(), item.ID)
	if err != nil || restored.AuthorEmail != "" || restored.ContentSource != emojiContent {
		t.Fatal(restored, err)
	}
}
