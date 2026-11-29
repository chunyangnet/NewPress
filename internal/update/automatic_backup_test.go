package update

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"newpress.local/newpress/internal/config"
)

func TestSupervisorRestoresServingVersionWhenAutomaticBackupFails(t *testing.T) {
	t.Setenv("NEWPRESS_TEST_UPDATE_CHILD", "1")
	t.Setenv("NEWPRESS_TEST_FAIL_BACKUP", "1")
	t.Setenv("NEWPRESS_UPDATE_OBSERVE_FOR", "2s")
	root := t.TempDir()
	t.Setenv("NEWPRESS_UPDATE_DIR", root)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := l.Addr().String()
	l.Close()
	t.Setenv("NEWPRESS_ADDR", address)
	cfg := config.Config{Address: address, DataDir: t.TempDir(), ThemesDir: t.TempDir(), PluginsDir: t.TempDir()}
	m, err := New(root, "0.1.0-dev", cfg.ThemesDir, true)
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Run(ctx, cfg) }()
	t.Cleanup(func() {
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(10 * time.Second):
			t.Error("supervisor did not stop")
		}
	})
	client := http.Client{Timeout: time.Second}
	ready := false
	for until := time.Now().Add(10 * time.Second); time.Now().Before(until); {
		r, err := client.Get("http://" + address + "/health/ready")
		if err == nil {
			r.Body.Close()
			ready = r.StatusCode == 200
			if ready {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("seed never became ready")
	}
	time.Sleep(time.Second)
	r := copyTestRelease(t, root, "0.2.0", false)
	state := State{ID: r.ID, Target: r.Version, StartedAt: time.Now().UTC()}
	state.step("queued", 82, "fixture update")
	if err := m.save(state); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(root, "request.json"), Transaction{Generation: LauncherGeneration, Expires: time.Now().Add(time.Hour), Candidate: r, State: state}); err != nil {
		t.Fatal(err)
	}
	result := waitPhase(t, m, "rolled_back")
	var active Release
	if err := readJSON(filepath.Join(root, "active.json"), &active); err != nil || active.Version != "0.1.0-dev" {
		t.Fatal("backup failure selected candidate", active, err)
	}
	found := false
	for _, log := range result.Logs {
		found = found || strings.Contains(log.Message, "自动备份或恢复验证失败")
	}
	if !found {
		t.Fatal("missing actionable backup failure")
	}
	if _, err := os.Stat(filepath.Join(root, "backup-"+r.ID+".json")); !os.IsNotExist(err) {
		t.Fatal("failed backup has successful receipt")
	}
	response, err := client.Get("http://" + address + "/health/ready")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != 200 {
		t.Fatal("old service not ready")
	}
}
