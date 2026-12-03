package commerce

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"newpress.local/newpress/internal/recognition"
	"newpress.local/newpress/internal/virtualcurrency"
)

var (
	ErrCodeUnavailable    = errors.New("redemption code unavailable")
	ErrCodeBatch          = errors.New("redemption batch already issued")
	ErrCodeAsset          = errors.New("redemption asset unavailable")
	ErrRedemptionCapacity = errors.New("redemption store capacity reached")
)

const maxRedemptionCodes = 20000
const maxCodeUses = 1000
const maxRedemptionClaims = 100000

type RedemptionAsset struct {
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	Name      string `json:"name"`
	Amount    int64  `json:"amount,string"`
	Precision int    `json:"precision"`
}

func (a RedemptionAsset) Label() string {
	switch a.Kind {
	case "currency", "experience":
		return a.Name + " × " + virtualcurrency.FormatAmount(a.Amount, a.Precision)
	case "membership":
		return a.Name + " · " + stringID(a.Amount) + " 天"
	case "title", "medal":
		return a.Name + " · 长期"
	default:
		return a.Name + " × 1"
	}
}

type RedemptionCode struct {
	ID       string          `json:"id"`
	Hint     string          `json:"hint"`
	Title    string          `json:"title"`
	Asset    RedemptionAsset `json:"asset"`
	Issuer   int64           `json:"issuer,string"`
	Batch    string          `json:"batch"`
	Limit    int             `json:"limit"`
	Used     int             `json:"used"`
	Created  time.Time       `json:"created_at"`
	Expires  time.Time       `json:"expires_at"`
	Disabled bool            `json:"disabled"`
}
type RedemptionClaim struct {
	CodeID    string    `json:"code_id"`
	UserID    int64     `json:"user_id,string"`
	Request   string    `json:"request"`
	Created   time.Time `json:"created_at"`
	Completed time.Time `json:"completed_at"`
}
type IssueCodesInput struct {
	Title     string `json:"title"`
	Kind      string `json:"kind"`
	Key       string `json:"key"`
	Amount    string `json:"amount"`
	Count     int    `json:"count"`
	Limit     int    `json:"limit"`
	ValidDays int    `json:"valid_days"`
	RequestID string `json:"request_id"`
}
type RedemptionRecord struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	Reward  string    `json:"reward"`
	Kind    string    `json:"kind"`
	Hint    string    `json:"hint"`
	UserID  int64     `json:"user_id,string"`
	Created time.Time `json:"created_at"`
	Pending bool      `json:"pending"`
}

func redemptionRecord(c RedemptionCode, r RedemptionClaim) RedemptionRecord {
	return RedemptionRecord{ID: r.Request, Title: c.Title, Reward: c.Asset.Label(), Kind: c.Asset.Kind, Hint: c.Hint, UserID: r.UserID, Created: r.Created, Pending: r.Completed.IsZero()}
}

// Codes carry 120 bits of entropy. Only the digest and a four-character hint survive issuance.
func newBearerCode() (string, string, string) {
	var entropy [15]byte
	rand.Read(entropy[:])
	raw := base32.StdEncoding.EncodeToString(entropy[:])
	return strings.Join([]string{raw[:6], raw[6:12], raw[12:18], raw[18:]}, "-"), codeDigest(raw), raw[20:]
}
func codeDigest(raw string) string {
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}
func lookupCode(input string) (string, bool) {
	if len(input) > 64 {
		return "", false
	}
	raw := strings.ToUpper(strings.Map(func(r rune) rune {
		if r == '-' || r == ' ' || r == '\t' || r == '\r' || r == '\n' {
			return -1
		}
		return r
	}, input))
	if len(raw) != 24 || strings.Trim(raw, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" {
		return "", false
	}
	return codeDigest(raw), true
}
func claimKey(codeID string, user int64) string { return codeID + ":" + strconv.FormatInt(user, 10) }

// File storage holds its update lock while settling an asset. PostgreSQL binds
// participating ledgers to the same transaction (including one-connection pools).
func (s *Service) updateRedemptions(ctx context.Context, fn func(context.Context, *State) error) error {
	run := func(bound context.Context, st *State) error {
		if err := virtualcurrency.CheckWriteAuthorization(bound); err != nil {
			return err
		}
		return fn(bound, st)
	}
	if backend, ok := s.Backend.(interface {
		UpdateRedemption(context.Context, func(context.Context, *State) error) error
	}); ok {
		return backend.UpdateRedemption(ctx, run)
	}
	return s.Backend.Update(ctx, func(st *State) error { return run(ctx, st) })
}
func (s *Service) IssueCodes(ctx context.Context, actor int64, in IssueCodesInput) ([]string, error) {
	if actor < 1 || !recognition.TextOK(in.Title, 1, 60) || in.Count < 1 || in.Count > 100 || in.Limit < 1 || in.Limit > maxCodeUses || in.ValidDays < 0 || in.ValidDays > 3650 || !virtualcurrency.ValidRequestID(in.RequestID) {
		return nil, ErrInvalid
	}
	asset, err := s.resolveRedemptionAsset(ctx, in)
	if err != nil {
		return nil, err
	}
	codes := make([]string, 0, in.Count)
	err = s.updateRedemptions(ctx, func(_ context.Context, st *State) error {
		for _, c := range st.Codes {
			if c.Issuer == actor && c.Batch == in.RequestID {
				return ErrCodeBatch
			}
		}
		if len(st.Codes)+in.Count > maxRedemptionCodes {
			return ErrRedemptionCapacity
		}
		if st.Codes == nil {
			st.Codes = make(map[string]RedemptionCode)
		}
		now := time.Now().UTC()
		var expires time.Time
		if in.ValidDays > 0 {
			expires = now.AddDate(0, 0, in.ValidDays)
		}
		for len(codes) < in.Count {
			raw, id, hint := newBearerCode()
			if _, exists := st.Codes[id]; exists {
				continue
			}
			st.Codes[id] = RedemptionCode{ID: id, Hint: hint, Title: in.Title, Asset: asset, Issuer: actor, Batch: in.RequestID, Limit: in.Limit, Created: now, Expires: expires}
			codes = append(codes, raw)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return codes, nil
}

func (s *Service) DisableCode(ctx context.Context, id string) error {
	return s.updateRedemptions(ctx, func(_ context.Context, st *State) error {
		c, ok := st.Codes[id]
		if !ok {
			return ErrCodeUnavailable
		}
		c.Disabled = true
		st.Codes[id] = c
		return nil
	})
}

type CodePreview struct {
	Title   string `json:"title"`
	Reward  string `json:"reward"`
	Kind    string `json:"kind"`
	UserID  int64  `json:"user_id,string"`
	Claimed bool   `json:"claimed"`
	Pending bool   `json:"pending"`
}

func (c RedemptionCode) available(now time.Time) bool {
	return c.Status(now) == "available"
}

func (c RedemptionCode) Status(now time.Time) string {
	switch {
	case c.Disabled:
		return "disabled"
	case c.Used >= c.Limit:
		return "exhausted"
	case !c.Expires.IsZero() && !now.Before(c.Expires):
		return "expired"
	default:
		return "available"
	}
}

// PreviewCode does not reserve capacity. Claims check the live limits again.
func (s *Service) PreviewCode(ctx context.Context, user int64, input string) (CodePreview, error) {
	id, ok := lookupCode(input)
	if !ok {
		return CodePreview{}, ErrCodeUnavailable
	}
	if user < 1 {
		return CodePreview{}, ErrInvalid
	}
	if err := s.user(ctx, user, false); err != nil {
		return CodePreview{}, err
	}
	st, err := s.Backend.Read(ctx)
	if err != nil {
		return CodePreview{}, err
	}
	c, ok := st.Codes[id]
	if !ok {
		return CodePreview{}, ErrCodeUnavailable
	}
	r, hasClaim := st.Claims[claimKey(id, user)]
	if !hasClaim && !c.available(time.Now().UTC()) {
		return CodePreview{}, ErrCodeUnavailable
	}
	return CodePreview{Title: c.Title, Reward: c.Asset.Label(), Kind: c.Asset.Kind, UserID: user, Claimed: hasClaim && !r.Completed.IsZero(), Pending: hasClaim && r.Completed.IsZero()}, nil
}
func (s *Service) RedeemCode(ctx context.Context, user int64, input string) (RedemptionRecord, bool, error) {
	id, ok := lookupCode(input)
	if !ok {
		return RedemptionRecord{}, false, ErrCodeUnavailable
	}
	if user < 1 {
		return RedemptionRecord{}, false, ErrInvalid
	}
	if err := s.user(ctx, user, false); err != nil {
		return RedemptionRecord{}, false, err
	}
	key := claimKey(id, user)
	// A positive replay or invalid code needs no disk rewrite. The locked update
	// below repeats every decision that can race with another claimant or revocation.
	st, err := s.Backend.Read(ctx)
	if err != nil {
		return RedemptionRecord{}, false, err
	}
	c, found := st.Codes[id]
	if !found {
		return RedemptionRecord{}, false, ErrCodeUnavailable
	}
	if r, found := st.Claims[key]; found && !r.Completed.IsZero() {
		return redemptionRecord(c, r), true, nil
	}
	var request string
	err = s.updateRedemptions(ctx, func(_ context.Context, st *State) error {
		c := st.Codes[id]
		if r, ok := st.Claims[key]; ok {
			request = r.Request
			return nil
		}
		now := time.Now().UTC()
		if !c.available(now) {
			return ErrCodeUnavailable
		}
		if len(st.Claims) >= maxRedemptionClaims {
			return ErrRedemptionCapacity
		}
		if st.Claims == nil {
			st.Claims = make(map[string]RedemptionClaim)
		}
		request = "redeem-" + NewID()
		st.Claims[key] = RedemptionClaim{CodeID: id, UserID: user, Request: request, Created: now}
		c.Used++
		st.Codes[id] = c
		return nil
	})
	if err != nil {
		return RedemptionRecord{}, false, err
	}
	return s.finishRedemption(ctx, key, request)
}

// RetryRedemption settles an existing claim owned by this user. Its receipt ID
// cannot reserve a new use, so the original bearer code need not be retained.
func (s *Service) RetryRedemption(ctx context.Context, user int64, request string) (RedemptionRecord, bool, error) {
	if user < 1 {
		return RedemptionRecord{}, false, ErrInvalid
	}
	if !strings.HasPrefix(request, "redeem-") || !validID(strings.TrimPrefix(request, "redeem-")) {
		return RedemptionRecord{}, false, ErrCodeUnavailable
	}
	if err := s.user(ctx, user, false); err != nil {
		return RedemptionRecord{}, false, err
	}
	st, err := s.Backend.Read(ctx)
	if err != nil {
		return RedemptionRecord{}, false, err
	}
	for key, claim := range st.Claims {
		if claim.UserID != user || claim.Request != request {
			continue
		}
		if !claim.Completed.IsZero() {
			return redemptionRecord(st.Codes[claim.CodeID], claim), true, nil
		}
		return s.finishRedemption(ctx, key, request)
	}
	return RedemptionRecord{}, false, ErrCodeUnavailable
}

func (s *Service) finishRedemption(ctx context.Context, key, request string) (RedemptionRecord, bool, error) {
	var result RedemptionRecord
	var replay bool
	var denial error
	err := s.updateRedemptions(ctx, func(bound context.Context, st *State) error {
		r, ok := st.Claims[key]
		if !ok || r.Request != request {
			return ErrCodeUnavailable
		}
		c := st.Codes[r.CodeID]
		if r.Completed.IsZero() {
			if err := s.grantRedemption(bound, c, r); err != nil {
				if !redemptionDenied(err) {
					// Keep the reservation until the ledger can confirm the outcome.
					return err
				}
				delete(st.Claims, key)
				c.Used--
				st.Codes[c.ID] = c
				denial = err
				return nil
			}
			r.Completed = time.Now().UTC()
			st.Claims[key] = r
		} else {
			replay = true
		}
		result = redemptionRecord(c, r)
		return nil
	})
	if err != nil {
		return RedemptionRecord{}, false, err
	}
	return result, replay, denial
}
func redemptionRecords(st State, user int64) []RedemptionRecord {
	out := []RedemptionRecord{}
	for _, r := range st.Claims {
		if user == 0 || r.UserID == user {
			out = append(out, redemptionRecord(st.Codes[r.CodeID], r))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Created.Equal(out[j].Created) {
			return out[i].ID < out[j].ID
		}
		return out[i].Created.After(out[j].Created)
	})
	return out[:min(50, len(out))]
}
func (s *Service) RedemptionHistory(ctx context.Context, user int64) ([]RedemptionRecord, error) {
	if user <= 0 {
		return nil, ErrInvalid
	}
	st, err := s.Backend.Read(ctx)
	if err != nil {
		return nil, err
	}
	return redemptionRecords(st, user), nil
}

func validateRedemptions(st State) error {
	if len(st.Codes) > maxRedemptionCodes || len(st.Claims) > maxRedemptionClaims {
		return ErrInvalid
	}
	counts := map[string]int{}
	seen := map[string]bool{}
	for k, r := range st.Claims {
		c, ok := st.Codes[r.CodeID]
		if !ok || r.UserID < 1 || k != claimKey(r.CodeID, r.UserID) || !strings.HasPrefix(r.Request, "redeem-") || !validID(strings.TrimPrefix(r.Request, "redeem-")) || seen[r.Request] || r.Created.Before(c.Created) || !r.Completed.IsZero() && r.Completed.Before(r.Created) {
			return ErrInvalid
		}
		seen[r.Request] = true
		counts[r.CodeID]++
	}
	for id, c := range st.Codes {
		if len(id) != 64 || strings.Trim(id, "0123456789abcdef") != "" || id != c.ID || len(c.Hint) != 4 || strings.Trim(c.Hint, "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567") != "" || !recognition.TextOK(c.Title, 1, 60) || c.Issuer < 1 || !virtualcurrency.ValidRequestID(c.Batch) || c.Limit < 1 || c.Limit > maxCodeUses || c.Used != counts[id] || c.Used > c.Limit || c.Created.IsZero() || !c.Expires.IsZero() && !c.Expires.After(c.Created) || !c.Asset.valid() {
			return ErrInvalid
		}
	}
	return nil
}
