package update

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"newpress.local/newpress/internal/config"
	"newpress.local/newpress/internal/packagefs"
	"newpress.local/newpress/internal/version"
)

// A replaced launcher must also retire the old serving executable: otherwise
// its old admission code would continue demanding manual receipts. The local
// installed seed is trusted by deployment, and inherits the active theme tree.
func (m *Manager) prepareLauncherRefresh(ctx context.Context, seed string, cfg config.Config, active Release) (string, error) {
	if active.ID == "" {
		return "", nil
	}
	if err := validateRelease(m.root, seed, active, false); err != nil {
		return "", err
	}
	probe, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	output, err := exec.CommandContext(probe, executable(m.root, active, seed), "update-info").Output()
	var info struct {
		Generation string `json:"launcher_generation"`
	}
	if err != nil || json.Unmarshal(output, &info) != nil {
		return "", errors.New("无法核对已部署版本的托管协议")
	}
	if info.Generation == LauncherGeneration {
		return "", nil
	}
	if version.Version != active.Version && !newer(version.Version, active.Version) {
		return "", errors.New("请部署不低于当前运行版本的托管程序，以启用自动备份")
	}
	lock, err := m.lock()
	if err != nil {
		return "", err
	}
	defer lock.Close()
	id := randomID()
	state := State{ID: id, Target: version.Version, Previous: active.Version, StartedAt: time.Now().UTC(), Logs: []Log{}}
	state.step("staging", 74, "正在准备已部署的新托管程序，保留当前主题")
	if err := m.save(state); err != nil {
		return "", err
	}
	path := filepath.Join(m.root, "releases", id)
	if err := packagefs.MkdirAllNoSymlink(filepath.Join(path, "bin"), 0700); err != nil {
		return "", err
	}
	queued := false
	defer func() {
		if !queued {
			_ = os.RemoveAll(path)
		}
	}()
	if err := copyThemes(ctx, releaseThemes(m.root, active, cfg.ThemesDir), filepath.Join(path, "themes")); err != nil {
		return "", err
	}
	source, _, err := packagefs.OpenRegularNoSymlink(seed)
	if err != nil {
		return "", err
	}
	defer source.Close()
	target, err := os.OpenFile(filepath.Join(path, "bin", binaryName()), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return "", err
	}
	_, copyErr := io.Copy(target, source)
	syncErr := target.Sync()
	closeErr := target.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return "", err
	}
	hash, err := hashFile(filepath.Join(path, "bin", binaryName()))
	if err != nil {
		return "", err
	}
	release := Release{ID: id, Version: version.Version, BinaryHash: hash}
	if err := writeJSON(filepath.Join(path, "release.json"), release); err != nil {
		return "", err
	}
	state.step("queued", 82, "正在启用已部署的新托管程序，保留当前主题并自动验证备份")
	if err := m.save(state); err != nil {
		return "", err
	}
	if err := writeJSON(filepath.Join(m.root, "request.json"), Transaction{Generation: LauncherGeneration, Expires: time.Now().Add(time.Hour), Candidate: release, Previous: active, State: state}); err != nil {
		return "", err
	}
	queued = true
	return id, nil
}
