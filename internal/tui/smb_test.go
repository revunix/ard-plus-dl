package tui

import (
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"

	"github.com/revunix/ard-plus-dl/internal/app"
	"github.com/revunix/ard-plus-dl/internal/config"
	"github.com/revunix/ard-plus-dl/internal/store"
)

type memSecret struct {
	value string
}

func (s *memSecret) Get() (string, error) {
	if s.value == "" {
		return "", errNoSecret
	}
	return s.value, nil
}

func (s *memSecret) Set(value string) error {
	s.value = value
	return nil
}

func (s *memSecret) Clear() error {
	s.value = ""
	return nil
}

func (s *memSecret) Backend() string { return "test" }

var errNoSecret = &secretError{}

type secretError struct{}

func (*secretError) Error() string { return "no secret" }

func TestSettingsStoreSMBDestination(t *testing.T) {
	state, err := store.Open(filepath.Join(t.TempDir(), "library.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer state.Close()

	cfg := &config.Options{}
	secrets := &memSecret{}
	var gotURL, gotUser, gotPassword, gotDomain string
	calls := 0
	model := newModel(Options{
		Config:     cfg,
		Store:      state,
		SMBSecrets: secrets,
		SetSMB: func(url, user, password, domain string) error {
			calls++
			gotURL, gotUser, gotPassword, gotDomain = url, user, password, domain
			return nil
		},
	})
	model.openSettings()
	view := ansi.Strip(model.View())
	for _, want := range []string{"SMB-Ziel", "SMB-Benutzer", "SMB-Passwort", "SMB-Domäne", "Erscheinungsbild"} {
		if !strings.Contains(view, want) {
			t.Errorf("settings miss %q:\n%s", want, view)
		}
	}

	model.focusField(len(model.fields))
	model, _ = update(t, model, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'x'}})
	if got := model.smbFields[0].Value(); got != "x" {
		t.Fatalf("typing in the SMB target field yielded %q, want x", got)
	}
	if got := model.fields[0].Value(); got != "" {
		t.Fatalf("typing in an SMB field changed the URL field: %q", got)
	}
	model.smbFields[0].SetValue(" smb://nas/filme/ard ")
	model.smbFields[1].SetValue(" alice ")
	model.smbFields[2].SetValue("geheim")
	model.smbFields[3].SetValue(" WORK ")

	model, _ = update(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.startErr != nil {
		t.Fatalf("settings refused: %v", model.startErr)
	}
	if cfg.SMBURL != "smb://nas/filme/ard" || cfg.SMBUser != "alice" || cfg.SMBPassword != "geheim" || cfg.SMBDomain != "WORK" {
		t.Fatalf("config = %+v", cfg)
	}
	if calls != 1 || gotURL != cfg.SMBURL || gotUser != "alice" || gotPassword != "geheim" || gotDomain != "WORK" {
		t.Fatalf("SetSMB calls=%d args=%q/%q/%q/%q", calls, gotURL, gotUser, gotPassword, gotDomain)
	}
	if secrets.value != "geheim" {
		t.Fatalf("stored SMB password = %q", secrets.value)
	}
	for key, want := range map[string]string{
		store.SettingSMBURL:    "smb://nas/filme/ard",
		store.SettingSMBUser:   "alice",
		store.SettingSMBDomain: "WORK",
	} {
		if got, _ := state.Setting(key); got != want {
			t.Errorf("%s = %q, want %q", key, got, want)
		}
	}

	// Clearing the destination turns uploads off again.
	model = newModel(Options{Config: cfg, Store: state, SMBSecrets: secrets, SetSMB: func(url, user, password, domain string) error {
		calls++
		gotURL = url
		return nil
	}})
	model.openSettings()
	model.smbFields[0].SetValue("")
	model.smbFields[2].SetValue("")
	model, _ = update(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.startErr != nil {
		t.Fatalf("empty SMB target refused: %v", model.startErr)
	}
	if cfg.SMBURL != "" || calls != 2 || gotURL != "" {
		t.Fatalf("clearing failed: cfg=%q calls=%d gotURL=%q", cfg.SMBURL, calls, gotURL)
	}
	if secrets.value != "" {
		t.Fatalf("password not cleared: %q", secrets.value)
	}
}

func TestSettingsRejectInvalidSMBURL(t *testing.T) {
	cfg := &config.Options{SMBURL: "smb://nas/filme"}
	calls := 0
	model := newModel(Options{Config: cfg, SetSMB: func(url, user, password, domain string) error {
		calls++
		return nil
	}})
	model.openSettings()
	model.smbFields[0].SetValue("https://not-smb/share")
	model, _ = update(t, model, tea.KeyMsg{Type: tea.KeyEnter})
	if model.startErr == nil || !strings.Contains(model.startErr.Error(), "Invalid SMB URL") {
		t.Fatalf("startErr = %v, want invalid SMB URL", model.startErr)
	}
	if calls != 0 || cfg.SMBURL != "smb://nas/filme" {
		t.Fatalf("invalid settings were applied: calls=%d cfg=%q", calls, cfg.SMBURL)
	}
}

func TestSettingsTabsThroughSMBFields(t *testing.T) {
	model := newModel(Options{Config: &config.Options{}})
	model.formPurpose = formSettings
	model.focusField(1)
	seen := map[int]bool{}
	for range model.fieldCount() {
		seen[model.focus] = true
		model.focusField(model.nextField(1))
	}
	for _, index := range []int{1, 2, 3, 4, 5, 6, model.themeFieldIndex()} {
		if !seen[index] {
			t.Errorf("tab cycle missed field %d: %v", index, seen)
		}
	}
}

func TestUploadEventsShowInDownloadWindow(t *testing.T) {
	model := newModel(Options{Config: &config.Options{SMBURL: "smb://nas/filme"}, AutoStart: true})
	model, _ = update(t, model, tea.WindowSizeMsg{Width: 120, Height: 36})
	model.applyEvent(app.Event{Kind: app.EventQueued, Label: "Folge 1"})
	model.applyEvent(app.Event{Kind: app.EventProgress, Label: "Folge 1", Done: 1, Total: 2})
	model.applyEvent(app.Event{Kind: app.EventDone, Label: "Folge 1", Path: "/downloads/Show.S01/Folge.1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadQueued, Label: "Folge 1", Path: "/downloads/Show.S01/Folge.1.mp4", Remote: "Show.S01/Folge.1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadStarted, Label: "Folge 1", Path: "/downloads/Show.S01/Folge.1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadProgress, Label: "Folge 1", Path: "/downloads/Show.S01/Folge.1.mp4", Remote: "Show.S01/Folge.1.mp4", Done: 512, Total: 1024})

	view := ansi.Strip(model.View())
	for _, want := range []string{
		"Uploads", "lädt hoch", "50% (512 B / 1.0 KB)", "SMB", "Show.S01/Folge.1.mp4",
		"0 hochgeladen · 1 lädt", "Upload 0/1",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("download view misses %q:\n%s", want, view)
		}
	}

	model.applyEvent(app.Event{Kind: app.EventUploadDone, Label: "Folge 1", Path: "/downloads/Show.S01/Folge.1.mp4"})
	view = ansi.Strip(model.View())
	for _, want := range []string{"hochgeladen", "1 hochgeladen", "Upload 1/1"} {
		if !strings.Contains(view, want) {
			t.Errorf("finished upload view misses %q:\n%s", want, view)
		}
	}
}

func TestUploadFailureShowsInDownloadWindow(t *testing.T) {
	model := newModel(Options{Config: &config.Options{SMBURL: "smb://nas/filme"}, AutoStart: true})
	model, _ = update(t, model, tea.WindowSizeMsg{Width: 120, Height: 36})
	model.applyEvent(app.Event{Kind: app.EventUploadQueued, Label: "Folge 1", Path: "/downloads/Folge.1.mp4", Remote: "Show/Folge.1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadFailed, Label: "Folge 1", Path: "/downloads/Folge.1.mp4", Message: "SMB nicht erreichbar"})
	view := ansi.Strip(model.View())
	for _, want := range []string{"fehlgeschlagen", "Fehler: SMB nicht erreichbar", "1 fehlgeschlagen"} {
		if !strings.Contains(view, want) {
			t.Errorf("failed upload view misses %q:\n%s", want, view)
		}
	}
}

func TestCompletedUploadsCountOnSummary(t *testing.T) {
	model := newModel(Options{Config: &config.Options{}})
	model.applyEvent(app.Event{Kind: app.EventUploadQueued, Label: "Folge 1", Path: "/downloads/1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadDone, Label: "Folge 1", Path: "/downloads/1.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadQueued, Label: "Folge 2", Path: "/downloads/2.mp4"})
	model.applyEvent(app.Event{Kind: app.EventUploadFailed, Label: "Folge 2", Path: "/downloads/2.mp4", Message: "offline"})
	model, _ = update(t, model, RunDoneMsg{Err: nil})
	view := ansi.Strip(model.View())
	if !strings.Contains(view, "1 von 2 Uploads erfolgreich.") {
		t.Fatalf("summary misses upload counter:\n%s", view)
	}
}
