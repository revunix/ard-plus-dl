package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/revunix/ard-plus-dl/internal/config"
	"github.com/revunix/ard-plus-dl/internal/store"
)

type fakeRemote struct {
	mu       sync.Mutex
	puts     []string
	contents map[string]string
	fail     func(rel string) error

	blockFirst   bool
	firstStarted chan struct{}
	releaseFirst chan struct{}
	releaseOnce  sync.Once
	blockOnce    sync.Once
}

func newFakeRemote() *fakeRemote {
	return &fakeRemote{
		contents:     map[string]string{},
		firstStarted: make(chan struct{}),
		releaseFirst: make(chan struct{}),
	}
}

func (f *fakeRemote) release() {
	f.releaseOnce.Do(func() { close(f.releaseFirst) })
}

func (f *fakeRemote) Put(ctx context.Context, localPath, rel string, progress func(done, total int)) error {
	if f.blockFirst {
		f.blockOnce.Do(func() {
			close(f.firstStarted)
			select {
			case <-f.releaseFirst:
			case <-ctx.Done():
			}
		})
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	data, err := os.ReadFile(localPath)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(rel); err != nil {
			return err
		}
	}
	f.puts = append(f.puts, rel)
	f.contents[rel] = string(data)
	if progress != nil {
		progress(len(data)/2, len(data))
		progress(len(data), len(data))
	}
	return nil
}

func (f *fakeRemote) snapshot() ([]string, map[string]string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	puts := append([]string(nil), f.puts...)
	contents := make(map[string]string, len(f.contents))
	for k, v := range f.contents {
		contents[k] = v
	}
	return puts, contents
}

func uploadSeriesBackend() func(string, map[string]any) (string, int) {
	return seriesBackend(map[string][]map[string]any{
		"season-1": {
			episodeData("e1", 1, "Eins", "https://cdn.test/e1.mpd"),
			episodeData("e2", 2, "Zwei", "https://cdn.test/e2.mpd"),
		},
	})
}

func TestUploadRunsWhileNextEpisodeDownloads(t *testing.T) {
	opts := &config.Options{URL: "https://www.ardplus.de/details/s1", Automatic: true, Skip: 1}
	h := newHarness(t, opts)
	remote := newFakeRemote()
	remote.blockFirst = true
	h.app.Remote = remote
	t.Cleanup(remote.release)
	h.backend.setGraphQL(uploadSeriesBackend())

	e2Fetched := make(chan struct{})
	h.fetcher.onFetch = func(manifestURL, _ string) error {
		if !strings.Contains(manifestURL, "e2.mpd") {
			return nil
		}
		select {
		case <-remote.firstStarted:
		case <-time.After(2 * time.Second):
			remote.release()
			return errors.New("first upload did not start before e2 fetched")
		}
		close(e2Fetched)
		remote.release()
		return nil
	}

	if err := h.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	puts, contents := remote.snapshot()
	if len(puts) != 2 {
		t.Fatalf("uploaded = %v, want both episodes", puts)
	}
	for _, rel := range puts {
		if contents[rel] != "fake media" {
			t.Errorf("remote %s content = %q", rel, contents[rel])
		}
		if !strings.Contains(rel, "Test.Show.S01.") {
			t.Errorf("remote path %q lost its season directory", rel)
		}
	}
	if files := mp4Files(t, h.downloads); len(files) != 0 {
		t.Errorf("local mp4 files = %v, want none after upload", files)
	}
	logs := strings.Join(h.ui.logs(), "\n")
	if strings.Count(logs, "Hochgeladen:") != 2 {
		t.Errorf("logs missing upload lines:\n%s", logs)
	}
	if got := len(h.ui.eventsOf(EventUploadQueued)); got != 2 {
		t.Errorf("upload queued events = %d, want 2", got)
	}
	if got := len(h.ui.eventsOf(EventUploadStarted)); got != 2 {
		t.Errorf("upload started events = %d, want 2", got)
	}
	if got := len(h.ui.eventsOf(EventUploadProgress)); got < 2 {
		t.Errorf("upload progress events = %d, want at least 2", got)
	}
	if got := len(h.ui.eventsOf(EventUploadDone)); got != 2 {
		t.Errorf("upload done events = %d, want 2", got)
	}
	if got := len(h.ui.eventsOf(EventUploadFailed)); got != 0 {
		t.Errorf("upload failed events = %d, want 0", got)
	}
	for _, event := range h.ui.eventsOf(EventUploadProgress) {
		if event.Path == "" || event.Remote == "" || event.Total <= 0 {
			t.Errorf("upload progress event lacks path/remote/total: %+v", event)
		}
	}
}

func TestUploadFailureKeepsFailedFileAndReportsError(t *testing.T) {
	opts := &config.Options{URL: "https://www.ardplus.de/details/s1", Automatic: true, Skip: 1}
	h := newHarness(t, opts)
	remote := newFakeRemote()
	remote.fail = func(rel string) error {
		if strings.Contains(rel, "S01E01") {
			return errors.New("smb share offline")
		}
		return nil
	}
	h.app.Remote = remote
	h.backend.setGraphQL(uploadSeriesBackend())

	err := h.run()
	if err == nil || !strings.Contains(err.Error(), "1 upload(s) failed") || !strings.Contains(err.Error(), "smb share offline") {
		t.Fatalf("Run error = %v, want upload failure", err)
	}
	puts, _ := remote.snapshot()
	if len(puts) != 1 || !strings.Contains(puts[0], "S01E02") {
		t.Fatalf("uploaded = %v, want only E02", puts)
	}
	files := mp4Files(t, h.downloads)
	if len(files) != 1 || !strings.Contains(files[0], "S01E01") {
		t.Fatalf("local files = %v, want failed E01 kept locally", files)
	}
	if _, err := os.Stat(files[0]); err != nil {
		t.Fatalf("failed upload file missing: %v", err)
	}
	if logs := strings.Join(h.ui.logs(), "\n"); !strings.Contains(logs, "FEHLER: Upload fehlgeschlagen") {
		t.Errorf("logs missing upload failure:\n%s", logs)
	}
	failures := h.ui.eventsOf(EventUploadFailed)
	if len(failures) != 1 || failures[0].Message != "smb share offline" {
		t.Fatalf("upload failure events = %+v, want one with the reason", failures)
	}
}

func TestUploadRetriesExistingLocalFileOnNextRun(t *testing.T) {
	opts := &config.Options{URL: "https://www.ardplus.de/details/m1", Automatic: true, Skip: 1}
	h := newHarness(t, opts)
	remote := newFakeRemote()
	h.app.Remote = remote
	h.backend.setGraphQL(func(string, map[string]any) (string, int) {
		return dataResponse(map[string]any{
			"movie":  movieData("m1", "Test Film", "2020", "https://cdn.test/manifest.mpd"),
			"series": nil,
		})
	})
	final := h.finalMoviePath()
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(final, []byte("already here"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := h.run(); err != nil {
		t.Fatalf("Run: %v", err)
	}
	if len(h.fetcher.fetchList()) != 0 {
		t.Errorf("fetch must not run for an existing local file")
	}
	puts, contents := remote.snapshot()
	if len(puts) != 1 || contents[puts[0]] != "already here" {
		t.Fatalf("uploaded = %v, contents = %v", puts, contents)
	}
	if _, err := os.Stat(final); !os.IsNotExist(err) {
		t.Errorf("local file still exists after upload: %v", err)
	}
}

func TestUploadFailureKeepsLibraryEpisodePending(t *testing.T) {
	h, state := newLibraryHarness(t)
	const url = "https://www.ardplus.de/details/s1-show"
	entry := seedLibrary(t, state, url,
		store.EpisodeRef{ID: "e1", Title: "Folge Eins", Season: 1, Number: 1},
		store.EpisodeRef{ID: "e2", Title: "Folge Zwei", Season: 1, Number: 2},
	)
	h.backend.setGraphQL(downloadFixture().handler())
	remote := newFakeRemote()
	remote.fail = func(rel string) error {
		if strings.Contains(rel, "S01E01") {
			return errors.New("smb down")
		}
		return nil
	}
	h.app.Remote = remote

	err := h.app.DownloadNew(context.Background(), entry)
	if err == nil || !strings.Contains(err.Error(), "upload(s) failed") {
		t.Fatalf("DownloadNew error = %v, want upload failure", err)
	}
	pending, err := state.Pending(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	ids := episodeIDs(knownRefs(pending))
	if len(ids) != 1 || ids[0] != "e1" {
		t.Fatalf("pending = %v, want only e1 after its upload failed", ids)
	}

	remote.fail = nil
	if err := h.app.DownloadNew(context.Background(), entry); err != nil {
		t.Fatalf("second DownloadNew: %v", err)
	}
	pending, err = state.Pending(entry.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 0 {
		t.Fatalf("pending = %v, want none after retry", episodeIDs(knownRefs(pending)))
	}
	if files := mp4Files(t, h.downloads); len(files) != 0 {
		t.Errorf("local files = %v, want none after retry uploaded", files)
	}
}
