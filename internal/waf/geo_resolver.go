package waf

import (
	"context"
	"errors"
	"maps"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"newpress.local/newpress/internal/safehttp"
)

const maxGeoCache = 1024

type geoUsage struct {
	Day      string    `json:"day"`
	Count    int       `json:"count"`
	Cooldown time.Time `json:"cooldown"`
	Message  string    `json:"message"`
	Next     time.Time `json:"-"`
}

type geoDisk struct {
	Key     string               `json:"key"`
	Entries map[string]GeoResult `json:"entries"`
	Usage   map[string]geoUsage  `json:"usage"`
}

type geoJob struct {
	address   netip.Addr
	epoch     uint64
	ctx       context.Context
	providers []geoProvider
	done      chan struct{}
}

type geoResolver struct {
	mu                          sync.Mutex
	client                      *http.Client
	providers                   []geoProvider
	jobs                        chan geoJob
	priority                    chan geoJob
	stop                        chan struct{}
	wg                          sync.WaitGroup
	closed, started             bool
	epoch, generation, revision uint64
	ctx                         context.Context
	cancel                      context.CancelFunc
	settings                    GeoSettings
	networks                    map[netip.Prefix]string
	key                         string
	cache                       map[string]GeoResult
	usage                       map[string]geoUsage
	pending                     map[string]chan struct{}
	version, flushed            uint64
}

func newGeoResolver(client *http.Client) *geoResolver {
	if client == nil {
		client = safehttp.Client(4 * time.Second)
	}
	g := &geoResolver{client: client, providers: slices.Clone(geoProviders), jobs: make(chan geoJob, 256), priority: make(chan geoJob, 8), stop: make(chan struct{}), cache: map[string]GeoResult{}, usage: map[string]geoUsage{}, pending: map[string]chan struct{}{}}
	return g
}

func geoKey(settings GeoSettings) string {
	ids := slices.Clone(settings.Providers)
	slices.Sort(ids)
	return strings.Join(ids, ",")
}

// Called while the service's configuration lock is held. Workers never acquire
// that lock, and network I/O never runs under either configuration/traffic lock.
func (g *geoResolver) configure(settings Settings, generation uint64, lease context.Context, disk *geoDisk, reload bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.cancel != nil {
		g.cancel()
	}
	g.epoch++
	g.generation = generation
	g.revision = settings.Version
	g.settings = settings.GeoLookup
	g.settings.Providers = slices.Clone(settings.GeoLookup.Providers)
	g.networks = map[netip.Prefix]string{}
	for _, entry := range settings.GeoNetworks {
		if prefix, err := Network(entry.Network); err == nil {
			g.networks[prefix] = entry.Country
		}
	}
	key := geoKey(g.settings)
	if reload || key != g.key {
		g.cache = map[string]GeoResult{}
	}
	g.key = key
	g.pending = map[string]chan struct{}{}
	if reload {
		// Query budgets belong to this server's egress IP, so toggling or
		// reinstalling a plugin must not reset in-memory usage/cooldowns.
		if disk != nil {
			now := time.Now()
			for _, p := range g.providers {
				if u, ok := disk.Usage[p.id]; ok {
					u.Count = max(0, min(u.Count, 1000000))
					u.Next = time.Time{}
					u.Cooldown = minTime(u.Cooldown, now.Add(24*time.Hour))
					u.Message = geoText(u.Message)
					current := g.usage[p.id]
					if current.Day > u.Day {
						u.Day = current.Day
						u.Count = current.Count
					} else if current.Day == u.Day {
						u.Count = max(u.Count, current.Count)
					}
					if current.Cooldown.After(u.Cooldown) {
						u.Cooldown = current.Cooldown
						u.Message = current.Message
					}
					u.Next = current.Next
					g.usage[p.id] = u
				}
			}
			if disk.Key == key {
				for ip, r := range disk.Entries {
					address, err := netip.ParseAddr(ip)
					if len(g.cache) >= maxGeoCache {
						break
					}
					if err != nil || !safehttp.PublicIP(address) || ip != address.Unmap().String() || r.IP != ip || r.ExpiresAt.Before(now) || r.ExpiresAt.After(now.Add(24*time.Hour)) || r.QueriedAt.After(now) || len(r.Sources) > 3 {
						continue
					}
					// Recompute aggregate fields instead of trusting persisted scores.
					valid := len(r.Sources) > 0
					seen := map[string]bool{}
					for _, source := range r.Sources {
						if !slices.Contains(g.settings.Providers, source.Provider) || seen[source.Provider] || source.Status == "ok" && !validGeoCountry(source.CountryCode) {
							valid = false
						}
						seen[source.Provider] = true
					}
					if valid {
						result := geoConsensus(ip, r.Sources, r.QueriedAt)
						result.ExpiresAt = minTime(result.ExpiresAt, r.ExpiresAt)
						g.cache[ip] = result
					}
				}
			}
		}
	}
	g.version++
	if lease == nil {
		lease = context.Background()
		g.ctx, g.cancel = context.WithCancel(lease)
		g.cancel()
	} else {
		g.ctx, g.cancel = context.WithCancel(lease)
	}
	if !g.settings.Enabled || g.closed {
		g.cancel()
	}
	if g.ctx.Err() == nil && !g.started {
		g.started = true
		for range 2 {
			g.wg.Add(1)
			go g.run()
		}
	}
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func copyGeo(r GeoResult) GeoResult {
	r.Sources = slices.Clone(r.Sources)
	if r.Sources == nil {
		r.Sources = []GeoSource{}
	}
	return r
}

func (g *geoResolver) lookup(ip string, generation, revision uint64, priority bool) (GeoResult, <-chan struct{}) {
	r := GeoResult{IP: ip, Status: "private", Confidence: "unknown", Sources: []GeoSource{}}
	address, err := netip.ParseAddr(ip)
	if err != nil || !safehttp.PublicIP(address) {
		return r, nil
	}
	address = address.Unmap()
	ip = address.String()
	r.IP = ip
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed || g.generation != generation || g.revision != revision {
		r.Status = "disabled"
		return r, nil
	}
	for bits := address.BitLen(); bits >= 0; bits-- {
		if country := g.networks[netip.PrefixFrom(address, bits).Masked()]; country != "" {
			r.Status = "manual"
			r.CountryCode = country
			r.Confidence = "manual"
			return r, nil
		}
	}
	if !g.settings.Enabled || g.ctx == nil || g.ctx.Err() != nil {
		r.Status = "disabled"
		return r, nil
	}
	if cached, ok := g.cache[ip]; ok && time.Now().Before(cached.ExpiresAt) {
		cached = copyGeo(cached)
		cached.Cached = true
		return cached, nil
	}
	r.Status = "pending"
	if done, ok := g.pending[ip]; ok {
		return r, done
	}
	job := geoJob{address: address, epoch: g.epoch, ctx: g.ctx, done: make(chan struct{})}
	for _, p := range g.providers {
		if slices.Contains(g.settings.Providers, p.id) {
			job.providers = append(job.providers, p)
		}
	}
	queue := g.jobs
	if priority {
		queue = g.priority
	}
	select {
	case queue <- job:
		g.pending[ip] = job.done
		return r, job.done
	default:
		r.Status = "busy"
		return r, nil
	}
}

func (g *geoResolver) run() {
	defer g.wg.Done()
	for {
		var job geoJob
		select {
		case <-g.stop:
			return
		case job = <-g.priority:
		default:
			select {
			case <-g.stop:
				return
			case job = <-g.priority:
			case job = <-g.jobs:
			}
		}
		g.resolve(job)
	}
}

func (g *geoResolver) resolve(job geoJob) {
	defer close(job.done)
	if job.ctx.Err() != nil {
		return
	}
	sources := make([]GeoSource, len(job.providers))
	var wg sync.WaitGroup
	for i, p := range job.providers {
		wg.Add(1)
		go func() { defer wg.Done(); sources[i] = g.query(job, p) }()
	}
	wg.Wait()
	g.mu.Lock()
	defer g.mu.Unlock()
	if job.ctx.Err() != nil || g.epoch != job.epoch {
		return
	}
	ip := job.address.String()
	delete(g.pending, ip)
	if len(g.cache) >= maxGeoCache {
		oldest := ""
		var stamp time.Time
		for key, r := range g.cache {
			if oldest == "" || r.QueriedAt.Before(stamp) {
				oldest = key
				stamp = r.QueriedAt
			}
		}
		delete(g.cache, oldest)
	}
	g.cache[ip] = geoConsensus(ip, sources, time.Now().UTC())
	g.version++
}

// Reserve one spaced slot; concurrent workers recheck cooldown and quota at
// dispatch so another worker's 429 immediately stops subsequent queries.
func (g *geoResolver) query(job geoJob, p geoProvider) GeoSource {
	source := GeoSource{Provider: p.id, Status: "limited"}
	g.mu.Lock()
	u := g.usage[p.id]
	now := time.Now()
	if job.ctx.Err() != nil || g.epoch != job.epoch {
		g.mu.Unlock()
		source.Status = "error"
		source.Message = "查询已取消"
		return source
	}
	if u.Cooldown.After(now) {
		g.mu.Unlock()
		source.Message = "接口冷却中"
		return source
	}
	if u.Day == now.UTC().Format("2006-01-02") && p.daily > 0 && u.Count >= p.daily {
		g.mu.Unlock()
		source.Message = "今日查询额度已用完"
		return source
	}
	at := now
	if u.Next.After(at) {
		at = u.Next
	}
	u.Next = at.Add(p.interval)
	g.usage[p.id] = u
	g.mu.Unlock()
	if wait := time.Until(at); wait > 0 {
		timer := time.NewTimer(wait)
		defer timer.Stop()
		select {
		case <-job.ctx.Done():
			source.Status = "error"
			source.Message = "查询已取消"
			return source
		case <-timer.C:
		}
	}
	g.mu.Lock()
	u = g.usage[p.id]
	now = time.Now()
	if job.ctx.Err() != nil || g.epoch != job.epoch {
		g.mu.Unlock()
		source.Status = "error"
		source.Message = "查询已取消"
		return source
	}
	day := now.UTC().Format("2006-01-02")
	if u.Day != day {
		u.Day = day
		u.Count = 0
	}
	if u.Cooldown.After(now) || p.daily > 0 && u.Count >= p.daily {
		g.mu.Unlock()
		source.Message = "接口冷却或额度已用完"
		return source
	}
	u.Count++
	g.usage[p.id] = u
	g.version++
	g.mu.Unlock()
	ctx, cancel := context.WithTimeout(job.ctx, 4*time.Second)
	defer cancel()
	answer, cooldown := p.query(ctx, g.client, job.address)
	g.mu.Lock()
	defer g.mu.Unlock()
	if job.ctx.Err() == nil && g.epoch == job.epoch {
		u = g.usage[p.id]
		u.Message = answer.Message
		if cooldown > 0 {
			until := time.Now().Add(cooldown)
			if until.After(u.Cooldown) {
				u.Cooldown = until
			}
		}
		g.usage[p.id] = u
		g.version++
	}
	return answer
}

func (g *geoResolver) statuses() []GeoProviderStatus {
	g.mu.Lock()
	defer g.mu.Unlock()
	list := make([]GeoProviderStatus, 0, len(g.providers))
	day := time.Now().UTC().Format("2006-01-02")
	for _, p := range g.providers {
		u := g.usage[p.id]
		count := u.Count
		if u.Day != day {
			count = 0
		}
		list = append(list, GeoProviderStatus{p.id, p.name, p.limit, g.settings.Enabled && slices.Contains(g.settings.Providers, p.id), count, u.Cooldown, u.Message})
	}
	return list
}

func (g *geoResolver) dirty() bool { g.mu.Lock(); defer g.mu.Unlock(); return g.version != g.flushed }
func (g *geoResolver) snapshot() (*geoDisk, uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	d := &geoDisk{Key: g.key, Entries: map[string]GeoResult{}, Usage: maps.Clone(g.usage)}
	for ip, r := range g.cache {
		if time.Now().Before(r.ExpiresAt) {
			d.Entries[ip] = copyGeo(r)
		}
	}
	return d, g.version
}
func (g *geoResolver) markFlushed(version uint64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.flushed = version
}
func (g *geoResolver) close() {
	g.mu.Lock()
	if !g.closed {
		g.closed = true
		if g.cancel != nil {
			g.cancel()
		}
		close(g.stop)
	}
	g.mu.Unlock()
	g.wg.Wait()
	g.client.CloseIdleConnections()
}

func (s *Service) LookupGeography(ctx context.Context, ip string) (GeoResult, error) {
	address, err := netip.ParseAddr(strings.TrimSpace(ip))
	if err != nil || address.Zone() != "" {
		return GeoResult{}, errors.New("请输入有效的 IPv4 或 IPv6 地址")
	}
	r, err := s.load(ctx)
	if err != nil {
		return GeoResult{}, err
	}
	result, done := s.geo.lookup(address.Unmap().String(), r.generation, r.settings.Version, true)
	if done != nil {
		timer := time.NewTimer(6 * time.Second)
		defer timer.Stop()
		select {
		case <-ctx.Done():
			return GeoResult{}, ctx.Err()
		case <-done:
			result, _ = s.geo.lookup(address.Unmap().String(), r.generation, r.settings.Version, true)
			result.Cached = false
		case <-timer.C:
		}
	}
	return result, nil
}
