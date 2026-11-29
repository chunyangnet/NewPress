package update

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"newpress.local/newpress/internal/packagefs"
)

type Retention struct {
	Backups  int `json:"backups"`
	Releases int `json:"releases"`
}
type HistoryItem struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Version   string    `json:"version"`
	Bytes     int64     `json:"bytes"`
	Created   time.Time `json:"created_at"`
	Protected string    `json:"protected"`
}
type History struct {
	Policy      Retention     `json:"policy"`
	Revision    string        `json:"revision"`
	Items       []HistoryItem `json:"items"`
	Bytes       int64         `json:"bytes"`
	Reclaimable int64         `json:"reclaimable"`
}

var historyID = regexp.MustCompile(`^[a-f0-9]{32}$`)
var downloadName = regexp.MustCompile(`^download-[0-9]+\.zip$`)

func historyReleaseValid(r Release) bool {
	return ValidVersion(r.Version) && (r.ID == "" || historyID.MatchString(r.ID) && digestPattern.MatchString(r.BinaryHash))
}

func (m *Manager) retention() (Retention, error) {
	p := Retention{Backups: 3, Releases: 3}
	err := readJSON(filepath.Join(m.root, "retention.json"), &p)
	if errors.Is(err, os.ErrNotExist) {
		err = nil
	}
	if err != nil || p.Backups < 1 || p.Backups > 20 || p.Releases < 1 || p.Releases > 20 {
		return p, errors.New("历史保留数量须为 1 至 20")
	}
	return p, nil
}
func retentionRevision(p Retention) string {
	return digest([]byte(fmt.Sprintf("%d/%d", p.Backups, p.Releases)))
}

func (m *Manager) History() (History, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.history()
}
func (m *Manager) history() (History, error) {
	p, err := m.retention()
	if err != nil {
		return History{}, err
	}
	h := History{Policy: p, Revision: retentionRevision(p), Items: []HistoryItem{}}
	if _, err := packagefs.LstatNoSymlink(m.root); err != nil {
		return h, err
	}
	protected := map[string]string{}
	// Also pin what this process actually uses if a pointer file is removed.
	if historyID.MatchString(m.runningID) {
		protected["release:"+m.runningID] = "当前进程仍在使用"
	}
	themes, err := filepath.Abs(m.themes)
	if err == nil && filepath.Base(themes) == "themes" {
		id := filepath.Base(filepath.Dir(themes))
		expected, _ := filepath.Abs(filepath.Join(m.root, "releases", id, "themes"))
		if historyID.MatchString(id) && strings.EqualFold(themes, expected) {
			protected["release:"+id] = "当前进程仍在使用"
		}
	}
	for _, entry := range []struct{ name, reason string }{{"active.json", "当前运行版本"}, {"previous.json", "上一可回退版本"}} {
		var r Release
		if err := readJSON(filepath.Join(m.root, entry.name), &r); err == nil {
			if !historyReleaseValid(r) {
				return h, errors.New("版本引用无效，已暂停历史清理")
			}
			protected["release:"+r.ID] = entry.reason
		} else if !errors.Is(err, os.ErrNotExist) {
			return h, errors.New("无法读取版本引用，已暂停历史清理")
		}
	}
	for _, name := range []string{"transaction.json", "request.json"} {
		var tx Transaction
		if err := readJSON(filepath.Join(m.root, name), &tx); err == nil {
			if !historyReleaseValid(tx.Candidate) || tx.Previous.ID != "" && !historyReleaseValid(tx.Previous) || !historyID.MatchString(tx.State.ID) {
				return h, errors.New("更新事务引用无效，已暂停历史清理")
			}
			for _, r := range []Release{tx.Previous, tx.Candidate} {
				protected["release:"+r.ID] = "更新进行中"
			}
			protected["backup:"+tx.State.ID] = "更新恢复点"
		} else if !errors.Is(err, os.ErrNotExist) {
			return h, errors.New("无法读取更新事务，已暂停历史清理")
		}
	}
	var guard restartGuard
	if err := readJSON(filepath.Join(m.root, "guard.json"), &guard); err == nil {
		if !historyReleaseValid(guard.Candidate) || !historyReleaseValid(guard.Previous) || !historyID.MatchString(guard.State.ID) {
			return h, errors.New("重启保护引用无效，已暂停历史清理")
		}
		if time.Now().Before(guard.Until) {
			protected["release:"+guard.Candidate.ID] = "重启保护中"
			protected["release:"+guard.Previous.ID] = "重启保护回退版本"
			protected["backup:"+guard.State.ID] = "重启保护恢复点"
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return h, errors.New("无法读取重启保护，已暂停历史清理")
	}
	// A serving child may be newer than active.json during health observation.
	state, err := m.state()
	if err != nil {
		return h, err
	}
	if state.BlocksChanges() {
		protected["release:"+state.ID] = "正在验证的版本"
		protected["backup:"+state.ID] = "更新恢复点"
	}
	add := func(item HistoryItem, path string) error {
		info, err := packagefs.LstatNoSymlink(path)
		if err != nil {
			return errors.New("历史目录含链接或无法读取，请检查更新目录")
		}
		item.Created = info.ModTime().UTC()
		item.Protected = protected[item.ID]
		err = filepath.WalkDir(path, func(p string, e fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if e.Type()&os.ModeSymlink != 0 {
				return errors.New("历史目录含符号链接，已停止清理")
			}
			if e.IsDir() {
				return nil
			}
			if !e.Type().IsRegular() {
				return errors.New("历史目录含特殊文件，已停止清理")
			}
			info, err := e.Info()
			if err == nil {
				item.Bytes += info.Size()
			}
			return err
		})
		if err != nil {
			return err
		}
		if item.Kind == "backup" {
			var receipt backupReceipt
			name := strings.TrimSuffix(path, ".zip") + ".json"
			if err := readJSON(name, &receipt); err == nil {
				item.Version = receipt.From + " → " + receipt.To
				if info, err := os.Stat(name); err == nil {
					item.Bytes += info.Size()
				}
			} else if !errors.Is(err, os.ErrNotExist) {
				return errors.New("备份记录无法读取，已停止清理")
			}
		}
		h.Items = append(h.Items, item)
		h.Bytes += item.Bytes
		return nil
	}
	releases := filepath.Join(m.root, "releases")
	if _, err := packagefs.LstatNoSymlink(releases); err != nil && !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	entries, err := os.ReadDir(releases)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return h, err
	}
	for _, e := range entries {
		if !historyID.MatchString(e.Name()) {
			continue
		}
		if !e.IsDir() {
			return h, errors.New("历史版本路径异常，已停止清理")
		}
		var r Release
		path := filepath.Join(releases, e.Name())
		if err := readJSON(filepath.Join(path, "release.json"), &r); errors.Is(err, os.ErrNotExist) {
			r = Release{ID: e.Name(), Version: "未完成的准备文件"}
		} else if err != nil || r.ID != e.Name() {
			return h, errors.New("历史版本记录无效，已停止清理")
		}
		if err := add(HistoryItem{ID: "release:" + e.Name(), Kind: "release", Version: r.Version}, path); err != nil {
			return h, err
		}
	}
	entries, err = os.ReadDir(m.root)
	if err != nil {
		return h, err
	}
	for _, e := range entries {
		name := e.Name()
		id := strings.TrimSuffix(strings.TrimPrefix(name, "backup-"), ".zip")
		if name == "backup-"+id+".zip" && historyID.MatchString(id) {
			if e.IsDir() {
				return h, errors.New("备份路径异常，已停止清理")
			}
			if err := add(HistoryItem{ID: "backup:" + id, Kind: "backup"}, filepath.Join(m.root, name)); err != nil {
				return h, err
			}
		} else if downloadName.MatchString(name) {
			if err := add(HistoryItem{ID: "cache:" + name, Kind: "cache"}, filepath.Join(m.root, name)); err != nil {
				return h, err
			}
		}
	}
	sort.Slice(h.Items, func(i, j int) bool {
		if h.Items[i].Created.Equal(h.Items[j].Created) {
			return h.Items[i].ID > h.Items[j].ID
		}
		return h.Items[i].Created.After(h.Items[j].Created)
	})
	latest := false
	for i := range h.Items {
		if h.Items[i].Kind == "backup" && !latest {
			if h.Items[i].Protected == "" {
				h.Items[i].Protected = "最近一次可恢复备份"
			}
			latest = true
		}
		if h.Items[i].Protected == "" {
			h.Reclaimable += h.Items[i].Bytes
		}
	}
	return h, nil
}

func (m *Manager) ConfigureRetention(revision string, p Retention) (History, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return History{}, errors.New("更新服务已停止")
	}
	l, err := m.lock()
	if err != nil {
		return History{}, err
	}
	defer l.Close()
	current, err := m.retention()
	if err != nil {
		return History{}, err
	}
	if retentionRevision(current) != revision {
		return History{}, errors.New("保留规则已变化，请刷新后重试")
	}
	if p.Backups < 1 || p.Backups > 20 || p.Releases < 1 || p.Releases > 20 {
		return History{}, errors.New("历史保留数量须为 1 至 20")
	}
	if err := writeJSON(filepath.Join(m.root, "retention.json"), p); err != nil {
		return History{}, err
	}
	return m.history()
}

// Cleanup with an empty id rotates history; a nonempty id deletes one eligible
// item. Resolve references again under the same lock used by installation.
func (m *Manager) Cleanup(id string) (History, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return History{}, errors.New("更新服务已停止")
	}
	l, err := m.lock()
	if err != nil {
		return History{}, err
	}
	defer l.Close()
	for _, name := range []string{"transaction.json", "request.json"} {
		if _, err := os.Lstat(filepath.Join(m.root, name)); !errors.Is(err, os.ErrNotExist) {
			return History{}, ErrBusy
		}
	}
	h, err := m.history()
	if err != nil {
		return h, err
	}
	root, err := os.OpenRoot(m.root)
	if err != nil {
		return h, err
	}
	defer root.Close()
	counts := map[string]int{}
	found := id == ""
	for _, item := range h.Items {
		if item.Kind == "release" && item.Protected == "当前运行版本" {
			continue
		}
		counts[item.Kind]++
		remove := id == item.ID
		if id == "" {
			remove = item.Kind == "cache" || item.Kind == "backup" && counts[item.Kind] > h.Policy.Backups || item.Kind == "release" && counts[item.Kind] > h.Policy.Releases
		}
		if !remove {
			continue
		}
		found = true
		if item.Protected != "" {
			if id != "" {
				return h, fmt.Errorf("无法删除：%s", item.Protected)
			}
			continue
		}
		_, key, _ := strings.Cut(item.ID, ":")
		var paths []string
		switch item.Kind {
		case "release":
			paths = []string{filepath.Join("releases", key)}
		case "backup":
			paths = []string{"backup-" + key + ".zip", "backup-" + key + ".json"}
		case "cache":
			paths = []string{key}
		}
		for _, path := range paths {
			if err = root.RemoveAll(path); err != nil {
				return h, errors.New("历史文件清理失败，请检查权限或文件占用")
			}
		}
	}
	if !found {
		return h, errors.New("历史文件不存在，请刷新后重试")
	}
	return m.history()
}
