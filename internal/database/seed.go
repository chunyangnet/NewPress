package database

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"newpress.local/newpress/internal/content"
)

func SeedDemo(ctx context.Context, pool *pgxpool.Pool) error {
	seedTx, err := pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin demo seed: %w", err)
	}
	defer seedTx.Rollback(ctx)
	var hasPosts bool
	if err := seedTx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM np_posts)`).Scan(&hasPosts); err != nil {
		return err
	}
	if hasPosts {
		return nil
	}

	var userID int64
	err = seedTx.QueryRow(ctx, `
		INSERT INTO np_users(username,email,password_hash,display_name,status)
		VALUES ('newpress','newpress@example.invalid','!disabled!','NewPress Team','system')
		ON CONFLICT (username) DO UPDATE SET display_name=EXCLUDED.display_name
		WHERE np_users.status='system'
		RETURNING id`).Scan(&userID)
	if err != nil {
		return fmt.Errorf("seed system author: %w", err)
	}
	for _, post := range content.NewMemoryRepository(true).PostsForSeed() {
		var postID int64
		err := seedTx.QueryRow(ctx, `
			INSERT INTO np_posts(author_id,type,status,slug,title,excerpt,content_source,content_html,cover_url,comment_status,metadata,published_at,created_at,updated_at,version)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15)
			ON CONFLICT (type,slug) DO NOTHING
			RETURNING id`,
			userID, post.Type, post.Status, post.Slug, post.Title, post.Excerpt,
			strings.TrimSpace(post.ContentSource), post.ContentHTML, post.CoverURL, post.CommentStatus,
			map[string]any{"category": post.Category, "author_name": post.AuthorName}, post.PublishedAt,
			post.CreatedAt, post.UpdatedAt, post.Version,
		).Scan(&postID)
		if errors.Is(err, pgx.ErrNoRows) {
			continue // Another writer owns this slug.
		}
		if err != nil {
			return fmt.Errorf("seed post %s: %w", post.Slug, err)
		}
		termInput := content.PostInput{Type: post.Type, Category: post.Category}
		for _, term := range post.Tags {
			termInput.TagNames = append(termInput.TagNames, term.Name)
		}
		categories, tags, err := resolvePostTerms(ctx, seedTx, termInput)
		if err != nil {
			return fmt.Errorf("resolve seed terms for %s: %w", post.Slug, err)
		}
		if err := replacePostTerms(ctx, seedTx, postID, categories, tags); err != nil {
			return fmt.Errorf("assign seed terms for %s: %w", post.Slug, err)
		}
		stored, err := queryPostByID(ctx, seedTx, postID, false)
		if err != nil {
			return fmt.Errorf("load seeded post: %w", err)
		}
		stored.Categories, stored.Tags = categories, tags
		snapshot, err := json.Marshal(stored)
		if err != nil {
			return fmt.Errorf("encode seeded revision: %w", err)
		}
		if _, err := seedTx.Exec(ctx, `INSERT INTO np_post_revisions(post_id,post_version,snapshot,actor,created_at) VALUES ($1,$2,$3,$4,$5)`,
			stored.ID, stored.Version, snapshot, stored.AuthorName, stored.UpdatedAt); err != nil {
			return fmt.Errorf("record seeded revision: %w", err)
		}
	}
	if err := seedTx.Commit(ctx); err != nil {
		return fmt.Errorf("commit demo seed: %w", err)
	}
	return nil
}

var _ content.Repository = (*PostRepository)(nil)
