package waf

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"newpress.local/newpress/internal/plugin"
	"newpress.local/newpress/internal/settingswrite"
)

const MaxEvents = 2000

type Event struct {
	ID          uint64    `json:"id"`
	Time        time.Time `json:"time"`
	IP          string    `json:"ip"`
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	RequestID   string    `json:"request_id"`
	CountryCode string    `json:"country_code,omitempty"`
	Decision
}

type Bucket struct {
	Time     time.Time `json:"time"`
	Requests uint64    `json:"requests"`
	Blocked  uint64    `json:"blocked"`
	Observed uint64    `json:"observed"`
}

type history struct {
	Since     time.Time `json:"since"`
	NextID    uint64    `json:"next_id"`
	Events    []Event   `json:"events"`
	Buckets   []Bucket  `json:"buckets"`
	Geography *geoDisk  `json:"geography,omitempty"`
}

type Status struct {
	Enabled      bool                 `json:"enabled"`
	Settings     Settings             `json:"settings"`
	Rules        []Rule               `json:"rules"`
	Since        time.Time            `json:"since"`
	Now          time.Time            `json:"now"`
	Events       []Event              `json:"events"`
	Buckets      []Bucket             `json:"buckets"`
	LastError    string               `json:"last_error"`
	MaxEvents    int                  `json:"max_events"`
	Geography    map[string]GeoResult `json:"geography"`
	GeoProviders []GeoProviderStatus  `json:"geo_providers"`
}

type runtime struct {
	settings   Settings
	generation uint64
	lease      context.Context
}
type rateWindow struct {
	start time.Time
	count int
}

type lifecycleStore interface {
	LifecycleRevision(context.Context, string) (uint64, error)
	WithDataContext(context.Context, string, bool, uint64, func(string, uint64) error) error
	ActiveContextFor(context.Context, string, uint64) (context.Context, error)
}

type Service struct {
	manager       lifecycleStore
	loadMu        sync.Mutex // never held together with mu while acquiring manager locks
	mu            sync.Mutex
	loaded        bool
	revision      uint64
	current       *runtime
	history       history
	eventNext     int
	lastPrune     time.Time
	lastRateSweep time.Time
	rate          map[string]rateWindow
	lastError     string
	dirty         bool
	worker        bool
	closed        bool
	stop          chan struct{}
	done          chan struct{}
	geo           *geoResolver
}

func New(manager *plugin.Manager) *Service {
	s := &Service{rate: map[string]rateWindow{}, stop: make(chan struct{}), done: make(chan struct{}), geo: newGeoResolver(nil)}
	if manager != nil {
		s.manager = manager
	}
	return s
}

func readSettings(dir string) (Settings, error) {
	// Only the newly introduced field gets migration defaults. Missing or
	// unknown existing policy fields must retain their strict validation.
	disk, err := plugin.ReadPrivate[struct {
		Settings
		GeoLookup *GeoSettings `json:"geo_lookup"`
	}](filepath.Join(dir, "settings.json"), 256<<10)
	s := disk.Settings
	if errors.Is(err, os.ErrNotExist) {
		return Defaults(), nil
	}
	if err != nil {
		return s, err
	}
	if disk.GeoLookup == nil {
		s.GeoLookup = defaultGeoSettings()
	} else {
		s.GeoLookup = *disk.GeoLookup
	}
	sidecar, sidecarErr := plugin.ReadPrivate[geoSettingsDisk](filepath.Join(dir, "geo-settings.json"), 4096)
	if sidecarErr != nil && !errors.Is(sidecarErr, os.ErrNotExist) {
		return s, sidecarErr
	}
	key := policyKey(s)
	for _, entry := range []geoSettingsEntry{sidecar.Current, sidecar.Previous} {
		if entry.Policy == key {
			s.GeoLookup = entry.Settings
			break
		}
	}
	return s, Validate(s)
}

func (s *Service) load(ctx context.Context) (*runtime, error) {
	if s == nil || s.manager == nil {
		return nil, plugin.ErrInactive
	}
	revision, err := s.manager.LifecycleRevision(ctx, plugin.WAF)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.loaded && s.revision == revision {
		value := s.current
		s.mu.Unlock()
		if value == nil {
			return nil, plugin.ErrInactive
		}
		return value, nil
	}
	s.mu.Unlock()
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	revision, err = s.manager.LifecycleRevision(ctx, plugin.WAF)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.loaded && s.revision == revision {
		value := s.current
		s.mu.Unlock()
		if value == nil {
			return nil, plugin.ErrInactive
		}
		return value, nil
	}
	s.mu.Unlock()
	var config Settings
	var generation uint64
	var persisted history
	var warning string
	err = s.manager.WithDataContext(ctx, plugin.WAF, false, 0, func(dir string, g uint64) error {
		generation = g
		var e error
		config, e = readSettings(dir)
		if e != nil {
			return e
		}
		persisted, e = plugin.ReadPrivate[history](filepath.Join(dir, "events.json"), 8<<20)
		if errors.Is(e, os.ErrNotExist) {
			persisted = history{Since: time.Now().UTC(), Events: []Event{}, Buckets: []Bucket{}}
		} else if e != nil || len(persisted.Events) > MaxEvents || len(persisted.Buckets) > 168 {
			persisted = history{Since: time.Now().UTC(), Events: []Event{}, Buckets: []Bucket{}}
			warning = "历史事件文件无法读取；防护继续运行，已开始新的记录"
		}
		geography, geoErr := plugin.ReadPrivate[geoDisk](filepath.Join(dir, "geography.json"), 8<<20)
		if geoErr == nil {
			persisted.Geography = &geography
		} else if !errors.Is(geoErr, os.ErrNotExist) {
			warning = "定位缓存无法读取；防护继续运行，定位缓存将重新生成"
		}
		return nil
	})
	if generation != 0 {
		revision = generation
	}
	// Cancellation and storage failures belong to this load attempt. Caching
	// them as an inactive installation would bypass protection on later requests.
	if err != nil && !errors.Is(err, plugin.ErrInactive) {
		return nil, err
	}
	var lease context.Context
	if err == nil {
		var leaseErr error
		lease, leaseErr = s.manager.ActiveContextFor(ctx, plugin.WAF, generation)
		// Installed but disabled plugins still expose their editable settings.
		if leaseErr != nil && !errors.Is(leaseErr, plugin.ErrInactive) {
			return nil, leaseErr
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loaded, s.revision = true, revision
	if err != nil {
		s.current = nil
		s.geo.configure(Defaults(), revision, nil, nil, true)
		return nil, err
	}
	s.lastError = warning
	s.current = &runtime{config, generation, lease}
	s.geo.configure(config, generation, lease, persisted.Geography, true)
	persisted.Geography = nil
	s.history = persisted
	s.eventNext = 0
	s.lastPrune = time.Time{}
	s.lastRateSweep = time.Time{}
	if s.history.Events == nil {
		s.history.Events = []Event{}
	}
	if s.history.Buckets == nil {
		s.history.Buckets = []Bucket{}
	}
	s.rate = map[string]rateWindow{}
	s.dirty = false
	if lease != nil && !s.worker && !s.closed {
		s.worker = true
		go s.run()
	}
	return s.current, nil
}

func (s *Service) run() {
	defer close(s.done)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			s.flush()
		case <-s.stop:
			s.flush()
			return
		}
	}
}

func (s *Service) Close() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.closed {
		close(s.stop)
		s.closed = true
	}
	worker := s.worker
	s.mu.Unlock()
	s.geo.close()
	if worker {
		<-s.done
	}
}

func (s *Service) flush() {
	s.mu.Lock()
	current, dirty := s.current, s.dirty
	s.mu.Unlock()
	if current == nil || !dirty && !s.geo.dirty() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	err := s.manager.WithDataContext(ctx, plugin.WAF, false, current.generation, func(dir string, _ uint64) error {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.current != current || !s.dirty && !s.geo.dirty() {
			return nil
		}
		snapshot := s.snapshotHistory()
		geography, geoVersion := s.geo.snapshot()
		if err := plugin.WritePrivate(filepath.Join(dir, "geography.json"), geography); err != nil {
			return err
		}
		if err := plugin.WritePrivate(filepath.Join(dir, "events.json"), snapshot); err != nil {
			return err
		}
		s.dirty = false
		s.geo.markFlushed(geoVersion)
		return nil
	})
	if err != nil && !errors.Is(err, plugin.ErrInactive) {
		s.mu.Lock()
		s.lastError = "事件写入磁盘失败，当前记录暂存于内存"
		s.mu.Unlock()
	}
}

func (s *Service) Save(ctx context.Context, settings Settings) (Settings, error) {
	settings = cloneSettings(settings)
	if err := Validate(settings); err != nil {
		return Settings{}, err
	}
	s.loadMu.Lock()
	defer s.loadMu.Unlock()
	err := s.manager.WithDataContext(ctx, plugin.WAF, false, 0, func(dir string, _ uint64) error {
		previous, err := readSettings(dir)
		if err != nil {
			return err
		}
		if previous.Version != settings.Version {
			return ErrConflict
		}
		if err = settingswrite.Check(ctx); err != nil {
			return err
		}
		settings.Version++
		encoded, err := json.Marshal(settings)
		if err != nil || len(encoded) > 256<<10 {
			return errors.New("WAF 配置总大小不能超过 256 KiB")
		}
		if err = writeSettings(dir, previous, settings); err != nil {
			return err
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.current != nil {
			copy := *s.current
			copy.settings = settings
			s.current = &copy
			s.geo.configure(settings, copy.generation, copy.lease, nil, false)
		} else {
			s.loaded = false
		}
		s.rate = map[string]rateWindow{}
		s.lastPrune = time.Time{}
		return nil
	})
	return cloneSettings(settings), err
}

func cloneSettings(settings Settings) Settings {
	settings.Rules = maps.Clone(settings.Rules)
	settings.Access = slices.Clone(settings.Access)
	settings.Custom = slices.Clone(settings.Custom)
	settings.GeoNetworks = slices.Clone(settings.GeoNetworks)
	settings.GeoLookup.Providers = slices.Clone(settings.GeoLookup.Providers)
	if settings.Access == nil {
		settings.Access = []AccessEntry{}
	}
	if settings.Custom == nil {
		settings.Custom = []CustomRule{}
	}
	if settings.GeoNetworks == nil {
		settings.GeoNetworks = []GeoNetwork{}
	}
	if settings.GeoLookup.Providers == nil {
		settings.GeoLookup.Providers = []string{}
	}
	return settings
}

// Keep request admission O(1) after the event buffer fills. Sort a bounded copy
// only for reads and persistence, never copy the whole log for each attack.
func (s *Service) snapshotHistory() history {
	copy := s.history
	copy.Events = slices.Clone(copy.Events)
	copy.Buckets = slices.Clone(copy.Buckets)
	slices.SortFunc(copy.Events, func(a, b Event) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return copy
}

func (s *Service) Status(ctx context.Context) (Status, error) {
	_, err := s.load(ctx)
	if err != nil {
		return Status{}, err
	}
	s.mu.Lock()
	r := s.current
	if r == nil {
		s.mu.Unlock()
		return Status{}, plugin.ErrInactive
	}
	now := time.Now().UTC()
	s.prune(now, r.settings.RetentionDays)
	// Clone settings too: callers cannot mutate the runtime's rule maps/slices.
	config := cloneSettings(r.settings)
	history := s.snapshotHistory()
	status := Status{Enabled: r.lease != nil && r.lease.Err() == nil, Settings: config, Rules: Rules(), Since: history.Since, Now: now, Events: history.Events, Buckets: history.Buckets, LastError: s.lastError, MaxEvents: MaxEvents, Geography: map[string]GeoResult{}}
	s.mu.Unlock()
	// Read cached results and schedule missing addresses; never wait on providers.
	// Newest events get first use of the bounded queue.
	for i := len(status.Events) - 1; i >= 0; i-- {
		e := &status.Events[i]
		result, ok := status.Geography[e.IP]
		if !ok {
			result, _ = s.geo.lookup(e.IP, r.generation, config.Version, false)
			status.Geography[e.IP] = result
		}
		e.CountryCode = result.CountryCode
	}
	status.GeoProviders = s.geo.statuses()
	return status, nil
}

func (s *Service) Inspect(r *http.Request, ip string) Decision {
	current, err := s.load(r.Context())
	if err != nil || current.lease == nil || current.lease.Err() != nil {
		return Decision{Action: "allow"}
	}
	input := readInput(r, ip, current.settings.BodyLimitKiB<<10)
	now := time.Now().UTC()
	result := Evaluate(current.settings, input, now)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.current == nil || s.current.generation != current.generation || current.lease.Err() != nil || r.Context().Err() != nil {
		return Decision{Action: "allow"}
	}
	if current.settings.Rules["rate"] && result.RuleID != "ip-allow" {
		window := s.rate[ip]
		if now.Sub(window.start) >= time.Minute {
			window = rateWindow{start: now}
		}
		if len(s.rate) >= 8192 && now.Sub(s.lastRateSweep) >= time.Minute {
			s.lastRateSweep = now
			for key, w := range s.rate {
				if now.Sub(w.start) >= time.Minute {
					delete(s.rate, key)
				}
			}
		}
		window.count++
		_, tracked := s.rate[ip]
		if !tracked && len(s.rate) >= 8192 || window.count > current.settings.RatePerMinute {
			result = builtin(current.settings, "rate", "来源 IP 超过每分钟请求限制")
		}
		if tracked || len(s.rate) < 8192 {
			s.rate[ip] = window
		}
	}
	s.prune(now, current.settings.RetentionDays)
	hour := now.Truncate(time.Hour)
	if len(s.history.Buckets) == 0 || !s.history.Buckets[len(s.history.Buckets)-1].Time.Equal(hour) {
		s.history.Buckets = append(s.history.Buckets, Bucket{Time: hour})
		if len(s.history.Buckets) > 168 {
			s.history.Buckets = s.history.Buckets[len(s.history.Buckets)-168:]
		}
	}
	bucket := &s.history.Buckets[len(s.history.Buckets)-1]
	bucket.Requests++
	if result.Action == "block" {
		bucket.Blocked++
	}
	if result.Action == "log" {
		bucket.Observed++
	}
	if result.Action != "allow" {
		s.history.NextID++
		path := r.URL.EscapedPath()
		if len(path) > 512 {
			path = path[:512]
		}
		event := Event{ID: s.history.NextID, Time: now, IP: ip, Method: r.Method, Path: path, RequestID: r.Header.Get("X-Request-ID"), Decision: result}
		if len(s.history.Events) < MaxEvents {
			s.history.Events = append(s.history.Events, event)
		} else {
			s.history.Events[s.eventNext] = event
			s.eventNext = (s.eventNext + 1) % MaxEvents
		}
		_, _ = s.geo.lookup(ip, current.generation, current.settings.Version, false)
	}
	s.dirty = true
	return result
}

func (s *Service) prune(now time.Time, days int) {
	if !s.lastPrune.IsZero() && now.Sub(s.lastPrune) < time.Minute {
		return
	}
	s.lastPrune = now
	cutoff := now.Add(-time.Duration(days) * 24 * time.Hour)
	previous := len(s.history.Events)
	s.history.Events = slices.DeleteFunc(s.history.Events, func(e Event) bool { return e.Time.Before(cutoff) })
	if len(s.history.Events) != previous {
		s.history.Events = s.snapshotHistory().Events
		s.eventNext = 0
		s.dirty = true
	}
	s.history.Buckets = slices.DeleteFunc(s.history.Buckets, func(b Bucket) bool { return b.Time.Before(now.Add(-167 * time.Hour).Truncate(time.Hour)) })
}
