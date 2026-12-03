package content

import (
	"context"
	"fmt"
	"maps"
	"math"
	"slices"
	"strings"
)

func (repository *MemoryRepository) ListPublishedByTerm(ctx context.Context, taxonomy, slug string, limit, offset int) (Term, []Post, int, error) {
	if err := ctx.Err(); err != nil {
		return Term{}, nil, 0, err
	}
	taxonomy = strings.ToLower(strings.TrimSpace(taxonomy))
	slug = NormalizeTermSlug(slug)
	if !ValidTaxonomy(taxonomy) || !ValidTermSlug(slug) {
		return Term{}, nil, 0, ErrTermNotFound
	}
	if limit <= 0 || limit > 100 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	if err := repository.mu.RLockContext(ctx); err != nil {
		return Term{}, nil, 0, err
	}
	defer repository.mu.RUnlock()
	if err := ctx.Err(); err != nil {
		return Term{}, nil, 0, err
	}
	term, ok := repository.termBySlugLocked(taxonomy, slug)
	if err := ctx.Err(); err != nil {
		return Term{}, nil, 0, err
	}
	if !ok {
		return Term{}, nil, 0, ErrTermNotFound
	}
	now := repository.now()
	// Retain indices into this locked snapshot, never complete post clones for
	// matches outside the requested page. Clamp before adding a large offset.
	prefix := 0
	if offset < len(repository.posts) {
		prefix = offset + min(limit, len(repository.posts)-offset)
	}
	window := publishedWindow{limit: prefix}
	window.before = func(a, b publishedCandidate) bool {
		left, right := &repository.posts[a.index], &repository.posts[b.index]
		if left.IsPinned() != right.IsPinned() {
			return left.IsPinned()
		}
		if !left.PublishedAt.Equal(right.PublishedAt) {
			return left.PublishedAt.After(right.PublishedAt)
		}
		if left.ID != right.ID {
			return left.ID > right.ID
		}
		return a.index < b.index
	}
	total := 0
	for index, post := range repository.posts {
		if err := ctx.Err(); err != nil {
			return Term{}, nil, 0, err
		}
		if post.Type != TypePost || !PublicAt(post, now) || !postHasTerm(post, term.ID) {
			continue
		}
		total++
		window.add(publishedCandidate{index: index})
	}
	if err := ctx.Err(); err != nil {
		return Term{}, nil, 0, err
	}
	window.order()
	start := min(offset, total)
	end := start + min(limit, total-start)
	var items []Post // The legacy term endpoint returns nil for an empty page.
	if end > start {
		items = make([]Post, end-start)
		for i := range items {
			if err := ctx.Err(); err != nil {
				return Term{}, nil, 0, err
			}
			items[i] = clonePost(repository.posts[window.items[start+i].index])
		}
	}
	term = repository.decorateTermHierarchyLocked(term)
	term.Count = total
	if err := ctx.Err(); err != nil {
		return Term{}, nil, 0, err
	}
	return term, items, total, nil
}

func (repository *MemoryRepository) ListTerms(ctx context.Context, query TermQuery) (TermList, error) {
	if err := ctx.Err(); err != nil {
		return TermList{}, err
	}
	query, err := NormalizeTermQuery(query)
	if err != nil {
		return TermList{}, err
	}
	if err := repository.mu.RLockContext(ctx); err != nil {
		return TermList{}, err
	}
	defer repository.mu.RUnlock()
	return listTermsLocked(ctx, repository.terms, repository.posts, repository.now, query)
}

func (repository *MemoryRepository) GetTermByID(ctx context.Context, id int64) (Term, error) {
	if err := repository.mu.RLockContext(ctx); err != nil {
		return Term{}, err
	}
	defer repository.mu.RUnlock()
	term, ok := repository.termByIDLocked(id)
	if !ok {
		return Term{}, ErrTermNotFound
	}
	return repository.taxonomyTermResult(ctx, term)
}

func (repository *MemoryRepository) CreateTerm(ctx context.Context, input TermInput) (Term, error) {
	normalized, fields := NormalizeTermInput(input)
	if len(fields) > 0 {
		return Term{}, &ValidationError{Fields: fields}
	}
	if err := repository.mu.LockContext(ctx); err != nil {
		return Term{}, err
	}
	defer repository.mu.Unlock()
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return Term{}, err
	}
	if repository.nextTermID < 1 || repository.nextTermID >= math.MaxInt64-1 {
		return Term{}, &ValidationError{Fields: map[string]string{"name": "分类编号已达到上限"}}
	}
	if repository.termSlugExistsLocked(normalized.Taxonomy, normalized.Slug, 0) {
		return Term{}, ErrTermSlugConflict
	}
	if err := repository.validateParentLocked(normalized.Taxonomy, normalized.ParentID, 0); err != nil {
		return Term{}, err
	}
	now := repository.now()
	term := Term{
		ID: repository.nextTermID, Taxonomy: normalized.Taxonomy, ParentID: normalized.ParentID,
		Slug: normalized.Slug, Name: normalized.Name, Description: normalized.Description,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	result := repository.decorateTermHierarchyLocked(term) // A newly allocated term has no links.
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return Term{}, err
	}
	repository.nextTermID++
	repository.terms = append(repository.terms, term)
	return result, nil
}

func (repository *MemoryRepository) UpdateTerm(ctx context.Context, id int64, mutation TermMutation, input TermInput) (Term, error) {
	normalized, fields := NormalizeTermInput(input)
	if len(fields) > 0 {
		return Term{}, &ValidationError{Fields: fields}
	}
	if err := repository.mu.LockContext(ctx); err != nil {
		return Term{}, err
	}
	defer repository.mu.Unlock()
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return Term{}, err
	}
	index := repository.termIndexLocked(id)
	if index < 0 {
		return Term{}, ErrTermNotFound
	}
	current := repository.terms[index]
	if mutation.ExpectedVersion <= 0 || current.Version != mutation.ExpectedVersion || current.Version == math.MaxInt64 {
		return Term{}, ErrTermVersionConflict
	}
	if normalized.Taxonomy != current.Taxonomy {
		return Term{}, &ValidationError{Fields: map[string]string{"taxonomy": "已创建的术语不能切换分类法"}}
	}
	if repository.termSlugExistsLocked(normalized.Taxonomy, normalized.Slug, id) {
		return Term{}, ErrTermSlugConflict
	}
	if err := repository.validateParentLocked(normalized.Taxonomy, normalized.ParentID, id); err != nil {
		return Term{}, err
	}
	current.ParentID = normalized.ParentID
	current.Slug = normalized.Slug
	current.Name = normalized.Name
	current.Description = normalized.Description
	current.Version++
	current.UpdatedAt = repository.now()
	updates, err := repository.prepareTaxonomyPosts(ctx, map[int64]Term{id: current}, nil, Term{})
	if err != nil {
		return Term{}, err
	}
	result, err := repository.taxonomyTermResult(ctx, current)
	if err != nil {
		return Term{}, err
	}
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return Term{}, err
	}
	repository.terms[index] = current
	for _, update := range updates {
		repository.posts[update.index] = update.post
	}
	return result, nil
}

func (repository *MemoryRepository) DeleteTerm(ctx context.Context, id int64, mutation TermMutation) error {
	if err := repository.mu.LockContext(ctx); err != nil {
		return err
	}
	defer repository.mu.Unlock()
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return err
	}
	index := repository.termIndexLocked(id)
	if index < 0 {
		return ErrTermNotFound
	}
	term := repository.terms[index]
	if mutation.ExpectedVersion <= 0 || term.Version != mutation.ExpectedVersion {
		return ErrTermVersionConflict
	}
	if term.System {
		return ErrTermProtected
	}
	now := repository.now()
	terms := make([]Term, 0, len(repository.terms)-1)
	replacements := make(map[int64]Term)
	var defaultCategory Term
	for _, child := range repository.terms {
		if err := ctx.Err(); err != nil {
			return err
		}
		if child.ID == term.ID {
			continue
		}
		if child.ParentID == term.ID {
			if child.Version == math.MaxInt64 {
				return ErrTermVersionConflict
			}
			child.ParentID, child.UpdatedAt, child.Version = term.ParentID, now, child.Version+1
			replacements[child.ID] = child
		}
		if child.System && child.Taxonomy == TaxonomyCategory {
			defaultCategory = child
		}
		terms = append(terms, child)
	}
	if defaultCategory.ID == 0 {
		return ErrTermProtected
	}
	updates, err := repository.prepareTaxonomyPosts(ctx, replacements, &term, defaultCategory)
	if err != nil {
		return err
	}
	if err := CheckTaxonomyWrite(ctx); err != nil {
		return err
	}
	repository.terms = terms
	for _, update := range updates {
		repository.posts[update.index] = update.post
	}
	return nil
}

type taxonomyPostUpdate struct {
	index int
	post  Post
}

func (repository *MemoryRepository) taxonomyTermResult(ctx context.Context, term Term) (Term, error) {
	now := repository.now()
	term.Count = 0
	for _, post := range repository.posts {
		if err := ctx.Err(); err != nil {
			return Term{}, err
		}
		if post.Type == TypePost && PublicAt(post, now) && postHasTerm(post, term.ID) {
			term.Count++
		}
	}
	term = repository.decorateTermHierarchyLocked(term)
	if err := ctx.Err(); err != nil {
		return Term{}, err
	}
	return term, nil
}

// Only detach relations and the metadata map being changed. Bodies, revisions
// and unrelated posts are immutable during this preparation. Publish all
// prepared records only after cancellation and authority checks succeed.
func (repository *MemoryRepository) prepareTaxonomyPosts(ctx context.Context, replacements map[int64]Term, removed *Term, fallback Term) ([]taxonomyPostUpdate, error) {
	var updates []taxonomyPostUpdate
	for index, post := range repository.posts {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		change := func(terms []Term) ([]Term, bool) {
			changed := false
			for _, term := range terms {
				if _, ok := replacements[term.ID]; ok || removed != nil && term.ID == removed.ID {
					changed = true
					break
				}
			}
			if !changed {
				return terms, false
			}
			result := slices.Clone(terms)
			if removed != nil {
				result = removeTerm(result, removed.ID)
			}
			for i, term := range result {
				if current, ok := replacements[term.ID]; ok {
					result[i] = current
				}
			}
			return result, true
		}
		categories, categoryChanged := change(post.Categories)
		tags, tagChanged := change(post.Tags)
		if !categoryChanged && !tagChanged {
			continue
		}
		post.Categories, post.Tags = categories, tags
		if categoryChanged {
			if post.Type == TypePost && len(post.Categories) == 0 {
				post.Categories = []Term{fallback}
			}
			post.Category = ""
			if len(post.Categories) > 0 {
				post.Category = post.Categories[0].Name
			}
			post.Meta = maps.Clone(post.Meta)
			if post.Meta == nil {
				post.Meta = make(map[string]any)
			}
			post.Meta["category"] = post.Category
		}
		updates = append(updates, taxonomyPostUpdate{index, post})
	}
	return updates, ctx.Err()
}

func (repository *MemoryRepository) attachLegacyTermsLocked(post *Post) {
	if post.Type != TypePost {
		post.Category = ""
		post.Categories = nil
		post.Tags = nil
		return
	}
	categoryName := strings.TrimSpace(post.Category)
	if categoryName == "" {
		categoryName = "未分类"
	}
	category := repository.ensureTermByNameLocked(TaxonomyCategory, categoryName)
	post.Category = category.Name
	post.Categories = []Term{category}
	for _, name := range demoPostTags[post.Slug] {
		post.Tags = append(post.Tags, repository.ensureTermByNameLocked(TaxonomyTag, name))
	}
	if post.Meta == nil {
		post.Meta = make(map[string]any)
	}
	post.Meta["category"] = post.Category
}

func (repository *MemoryRepository) resolvePostTermsLocked(input PostInput) ([]Term, []Term, error) {
	if input.Type != TypePost {
		return nil, nil, nil
	}
	categories := make([]Term, 0, max(1, len(input.CategoryIDs)))
	for _, id := range input.CategoryIDs {
		term, ok := repository.termByIDLocked(id)
		if !ok || term.Taxonomy != TaxonomyCategory {
			return nil, nil, &ValidationError{Fields: map[string]string{"category_ids": "所选分类不存在或已被删除"}}
		}
		categories = append(categories, term)
	}
	if len(categories) == 0 {
		name := strings.TrimSpace(input.Category)
		if name == "" {
			categories = append(categories, repository.defaultCategoryLocked())
		} else {
			categories = append(categories, repository.ensureTermByNameLocked(TaxonomyCategory, name))
		}
	}
	tags := make([]Term, 0, len(input.TagNames))
	for _, name := range input.TagNames {
		tags = append(tags, repository.ensureTermByNameLocked(TaxonomyTag, name))
	}
	return categories, tags, nil
}

func (repository *MemoryRepository) resolveSnapshotTermsLocked(post Post) ([]Term, []Term) {
	if post.Type != TypePost {
		return nil, nil
	}
	categories := make([]Term, 0, max(1, len(post.Categories)))
	for _, snapshot := range post.Categories {
		if term, ok := repository.termByIDLocked(snapshot.ID); ok && term.Taxonomy == TaxonomyCategory {
			categories = append(categories, term)
		} else if strings.TrimSpace(snapshot.Name) != "" {
			categories = append(categories, repository.ensureTermByNameLocked(TaxonomyCategory, snapshot.Name))
		}
	}
	tags := make([]Term, 0, len(post.Tags))
	for _, snapshot := range post.Tags {
		if term, ok := repository.termByIDLocked(snapshot.ID); ok && term.Taxonomy == TaxonomyTag {
			tags = append(tags, term)
		} else if strings.TrimSpace(snapshot.Name) != "" {
			tags = append(tags, repository.ensureTermByNameLocked(TaxonomyTag, snapshot.Name))
		}
	}
	return categories, tags
}

func (repository *MemoryRepository) ensureTermByNameLocked(taxonomy, name string) Term {
	name = strings.TrimSpace(name)
	for _, term := range repository.terms {
		if term.Taxonomy == taxonomy && strings.EqualFold(term.Name, name) {
			return term
		}
	}
	slug := NormalizeTermSlug(name)
	if slug == "" {
		slug = "term"
	}
	base := slug
	for suffix := 2; repository.termSlugExistsLocked(taxonomy, slug, 0); suffix++ {
		slug = TermSlugWithSuffix(base, suffix)
	}
	now := repository.now()
	term := Term{
		ID: repository.nextTermID, Taxonomy: taxonomy, Slug: slug, Name: name,
		Version: 1, CreatedAt: now, UpdatedAt: now,
	}
	repository.nextTermID++
	repository.terms = append(repository.terms, term)
	return term
}

func (repository *MemoryRepository) defaultCategoryLocked() Term {
	for _, term := range repository.terms {
		if term.Taxonomy == TaxonomyCategory && term.System {
			return term
		}
	}
	term := repository.ensureTermByNameLocked(TaxonomyCategory, "未分类")
	index := repository.termIndexLocked(term.ID)
	repository.terms[index].System = true
	return repository.terms[index]
}

func (repository *MemoryRepository) decorateTermLocked(term Term) Term {
	term.Count = repository.termCountLocked(term.ID)
	return repository.decorateTermHierarchyLocked(term)
}

func (repository *MemoryRepository) decorateTermHierarchyLocked(term Term) Term {
	term.Depth = repository.termDepthLocked(term)
	if term.ParentID > 0 {
		if parent, ok := repository.termByIDLocked(term.ParentID); ok {
			term.ParentName = parent.Name
		}
	}
	return term
}

func (repository *MemoryRepository) termDepthLocked(term Term) int {
	depth := 0
	seen := map[int64]bool{term.ID: true}
	for term.ParentID > 0 && depth < 20 {
		parent, ok := repository.termByIDLocked(term.ParentID)
		if !ok || seen[parent.ID] {
			break
		}
		seen[parent.ID] = true
		term = parent
		depth++
	}
	return depth
}

func (repository *MemoryRepository) validateParentLocked(taxonomy string, parentID, termID int64) error {
	if parentID == 0 {
		return nil
	}
	if taxonomy != TaxonomyCategory || parentID == termID {
		return ErrTermHierarchyConflict
	}
	parent, ok := repository.termByIDLocked(parentID)
	if !ok || parent.Taxonomy != taxonomy {
		return &ValidationError{Fields: map[string]string{"parent_id": "父级分类不存在"}}
	}
	seen := map[int64]bool{termID: true}
	for parent.ID > 0 {
		if seen[parent.ID] {
			return ErrTermHierarchyConflict
		}
		seen[parent.ID] = true
		if parent.ParentID == 0 {
			break
		}
		next, ok := repository.termByIDLocked(parent.ParentID)
		if !ok {
			break
		}
		parent = next
	}
	return nil
}

func (repository *MemoryRepository) refreshTermOnPostsLocked(term Term) {
	for postIndex := range repository.posts {
		post := &repository.posts[postIndex]
		for categoryIndex := range post.Categories {
			if post.Categories[categoryIndex].ID == term.ID {
				post.Categories[categoryIndex] = term
			}
		}
		for tagIndex := range post.Tags {
			if post.Tags[tagIndex].ID == term.ID {
				post.Tags[tagIndex] = term
			}
		}
		if len(post.Categories) > 0 {
			post.Category = post.Categories[0].Name
			if post.Meta == nil {
				post.Meta = make(map[string]any)
			}
			post.Meta["category"] = post.Category
		}
	}
}

func (repository *MemoryRepository) termCountLocked(termID int64) int {
	count := 0
	now := repository.now()
	for _, post := range repository.posts {
		if post.Type == TypePost && PublicAt(post, now) && postHasTerm(post, termID) {
			count++
		}
	}
	return count
}

func (repository *MemoryRepository) termIndexLocked(id int64) int {
	for index := range repository.terms {
		if repository.terms[index].ID == id {
			return index
		}
	}
	return -1
}

func (repository *MemoryRepository) termByIDLocked(id int64) (Term, bool) {
	index := repository.termIndexLocked(id)
	if index < 0 {
		return Term{}, false
	}
	return repository.terms[index], true
}

func (repository *MemoryRepository) termBySlugLocked(taxonomy, slug string) (Term, bool) {
	for _, term := range repository.terms {
		if term.Taxonomy == taxonomy && term.Slug == slug {
			return term, true
		}
	}
	return Term{}, false
}

func (repository *MemoryRepository) termSlugExistsLocked(taxonomy, slug string, exceptID int64) bool {
	for _, term := range repository.terms {
		if term.ID != exceptID && term.Taxonomy == taxonomy && term.Slug == slug {
			return true
		}
	}
	return false
}

func postHasTerm(post Post, termID int64) bool {
	for _, term := range post.Categories {
		if term.ID == termID {
			return true
		}
	}
	for _, term := range post.Tags {
		if term.ID == termID {
			return true
		}
	}
	return false
}

func removeTerm(terms []Term, id int64) []Term {
	result := terms[:0]
	for _, term := range terms {
		if term.ID != id {
			result = append(result, term)
		}
	}
	return result
}

var demoPostTags = map[string][]string{
	"welcome-to-newpress":         {"Go", "CMS", "架构"},
	"chunnel-design-system":       {"Chunnel", "界面设计", "主题"},
	"wasm-plugin-sandbox":         {"WASM", "插件", "安全"},
	"low-memory-production-stack": {"性能", "部署", "PostgreSQL"},
	"dense-layout-rhythm":         {"信息密度", "设计系统"},
	"wordpress-migration-map":     {"WordPress", "迁移", "兼容性"},
	"typed-hooks-and-outbox":      {"Hook", "Outbox", "事务"},
	"creator-membership-path":     {"创作者", "会员", "社区"},
	"postgres-content-model":      {"PostgreSQL", "JSONB", "数据模型"},
}

func taxonomyLabel(taxonomy string) string {
	if taxonomy == TaxonomyCategory {
		return "分类目录"
	}
	if taxonomy == TaxonomyTag {
		return "文章标签"
	}
	return fmt.Sprintf("分类法 %s", taxonomy)
}
