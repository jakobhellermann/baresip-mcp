package main

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWatchBaresipOutput(t *testing.T) {
	// Mixed stream the way baresip emits it: ANSI-colored warnings, a
	// \r-redrawn status ticker with no newlines, and two DTMF failures.
	input := "[0:00:31] audio=0/63530 (bit/s)    \r" +
		"[0:00:32] audio=0/63530 (bit/s)    \r" +
		"\x1b[31mcall: sending DTMF INFO failed (scode: 500)\x1b[;m\n" +
		"some unrelated line\n" +
		"call: sending DTMF INFO failed (connection reset)\n"

	tmp := t.TempDir()
	logFile, err := os.Create(filepath.Join(tmp, "baresip.log"))
	if err != nil {
		t.Fatal(err)
	}

	pr, pw := io.Pipe()
	var details []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchBaresipOutput(pr, logFile, func(detail string) {
			details = append(details, detail)
		})
	}()

	if _, err := pw.Write([]byte(input)); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	<-done

	if len(details) != 2 || details[0] != "scode: 500" || details[1] != "connection reset" {
		t.Fatalf("expected [scode: 500, connection reset], got %v", details)
	}

	// The tee must preserve the raw stream byte-for-byte.
	logged, err := os.ReadFile(filepath.Join(tmp, "baresip.log"))
	if err != nil {
		t.Fatal(err)
	}
	if string(logged) != input {
		t.Fatalf("log file diverges from raw stream:\n%q\nvs\n%q", logged, input)
	}
}

func TestWatchBaresipOutputNilCallback(t *testing.T) {
	tmp := t.TempDir()
	logFile, err := os.Create(filepath.Join(tmp, "baresip.log"))
	if err != nil {
		t.Fatal(err)
	}
	pr, pw := io.Pipe()
	done := make(chan struct{})
	go func() {
		defer close(done)
		watchBaresipOutput(pr, logFile, nil)
	}()
	if _, err := pw.Write([]byte("call: sending DTMF INFO failed (scode: 500)\n")); err != nil {
		t.Fatal(err)
	}
	pw.Close()
	<-done
}

func TestRenderConfigLoadsSrtpBeforeAccount(t *testing.T) {
	cfg := renderConfig(configParams{
		sipListen:   "0.0.0.0:0",
		modPath:     "/mods",
		srtpModule:  "module                  srtp.so",
		audioModule: "module coreaudio.so",
		ctrlPort:    4444,
	})

	srtp := strings.Index(cfg, "srtp.so")
	account := strings.Index(cfg, "account.so")
	if srtp < 0 || account < 0 {
		t.Fatalf("expected both modules in config, got:\n%s", cfg)
	}
	// account.so resolves an account's mediaenc as it parses the accounts file.
	// Loaded first, it drops mediaenc=srtp-mand with a mere warning and the
	// account then rejects every RTP/SAVP offer it is sent.
	if srtp > account {
		t.Errorf("srtp.so must be loaded before account.so, got:\n%s", cfg)
	}
}

func TestRenderConfigOmitsAbsentSrtpModule(t *testing.T) {
	cfg := renderConfig(configParams{sipListen: "0.0.0.0:0", modPath: "/mods", ctrlPort: 4444})

	if strings.Contains(cfg, "srtp.so") {
		t.Errorf("expected no srtp module line, got:\n%s", cfg)
	}
	if !strings.Contains(cfg, "module                  account.so") {
		t.Errorf("expected account.so to survive an empty srtp line, got:\n%s", cfg)
	}
}

func TestApplyAudioPlayerOverrideDefault(t *testing.T) {
	for _, env := range []string{"", "   ", "default"} {
		m, p, a, err := applyAudioPlayerOverride(env, "/mods",
			"module                  coreaudio.so", "audio_player coreaudio,default",
			"module                  aufile.so\naudio_source aufile,/tmp/g.wav")
		if err != nil {
			t.Fatalf("env %q: %v", env, err)
		}
		if m != "module                  coreaudio.so" || p != "audio_player coreaudio,default" || a != "" {
			t.Fatalf("env %q: expected platform defaults + empty alert, got %q / %q / %q", env, m, p, a)
		}
	}
}

func TestApplyAudioPlayerOverrideNone(t *testing.T) {
	// aufile.so already loaded via the greeting source → no extra module line.
	m, p, a, err := applyAudioPlayerOverride("none", "/mods",
		"module                  coreaudio.so", "audio_player coreaudio,default",
		"module                  aufile.so\naudio_source aufile,/tmp/g.wav")
	if err != nil {
		t.Fatal(err)
	}
	if m != "" {
		t.Errorf("expected no duplicate aufile module line, got %q", m)
	}
	if p != "audio_player aufile,/dev/null" || a != "audio_alert aufile,/dev/null" {
		t.Fatalf("expected player+alert on /dev/null, got %q / %q", p, a)
	}

	// silent-source fallback (ausine) → the override must load aufile.so.
	m, p, a, err = applyAudioPlayerOverride(" none ", "/mods",
		"module                  coreaudio.so", "audio_player coreaudio,default",
		"module                  ausine.so\naudio_source ausine,0")
	if err != nil {
		t.Fatal(err)
	}
	if m != "module                  aufile.so" {
		t.Errorf("expected aufile.so module line for ausine source, got %q", m)
	}
	if p != "audio_player aufile,/dev/null" || a != "audio_alert aufile,/dev/null" {
		t.Fatalf("expected player+alert on /dev/null, got %q / %q", p, a)
	}
}

func TestApplyAudioPlayerOverrideDeviceName(t *testing.T) {
	modPath := t.TempDir()
	if err := os.WriteFile(filepath.Join(modPath, "coreaudio.so"), nil, 0o644); err != nil {
		t.Fatal(err)
	}

	m, p, a, err := applyAudioPlayerOverride("baresip", modPath,
		"module                  coreaudio.so", "audio_player coreaudio,default",
		"module                  aufile.so\naudio_source aufile,/tmp/g.wav")
	if err != nil {
		t.Fatal(err)
	}
	wantM := "module                  coreaudio.so"
	wantP := "audio_player coreaudio,baresip"
	wantA := "audio_alert coreaudio,baresip"
	if m != wantM || p != wantP || a != wantA {
		t.Fatalf("got %q / %q / %q, want %q / %q / %q", m, p, a, wantM, wantP, wantA)
	}

	// Whitespace names must fail loudly: baresip cuts config values at the
	// first whitespace, so "Background Music" would silently become
	// "Background" and every call would fail at audio setup.
	for _, bad := range []string{"Background Music", "MacBook Pro Speakers\t", "Background Music (UI Sounds)"} {
		_, _, _, err = applyAudioPlayerOverride(bad, modPath, "", "", "")
		if err == nil {
			t.Fatalf("expected error for device name %q", bad)
		}
	}

	// A device override is useless without coreaudio.so — must fail loudly
	// instead of producing a config baresip can only reject at call time.
	_, _, _, err = applyAudioPlayerOverride("baresip", t.TempDir(), "", "", "")
	if err == nil {
		t.Fatal("expected error for missing coreaudio.so")
	}
}

func TestRenderConfigPlacesAudioAlert(t *testing.T) {
	cfg := renderConfig(configParams{
		sipListen:   "0.0.0.0:0",
		modPath:     "/mods",
		audioModule: "module                  coreaudio.so",
		ctrlPort:    4444,
		audioSource: "module                  aufile.so\naudio_source aufile,/tmp/g.wav",
		audioPlayer: "audio_player aufile,/dev/null",
		audioAlert:  "audio_alert aufile,/dev/null",
	})

	player := strings.Index(cfg, "audio_player")
	alert := strings.Index(cfg, "audio_alert")
	if player < 0 || alert < player {
		t.Fatalf("expected audio_alert after audio_player, got:\n%s", cfg)
	}
	if !strings.Contains(cfg, "audio_alert aufile,/dev/null") {
		t.Fatalf("expected audio_alert line verbatim, got:\n%s", cfg)
	}
}

func TestDetectModulePathFollowsBaresipOnPath(t *testing.T) {
	// nix layout: the PATH entry is a symlink into the install prefix
	prefix := t.TempDir()
	modules := filepath.Join(prefix, "lib", "baresip", "modules")
	if err := os.MkdirAll(modules, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modules, "ctrl_tcp.so"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(prefix, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(prefix, "bin", "baresip"), nil, 0o755); err != nil {
		t.Fatal(err)
	}
	profile := t.TempDir()
	if err := os.Symlink(filepath.Join(prefix, "bin", "baresip"), filepath.Join(profile, "baresip")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", profile)
	t.Setenv("BARESIP_MODPATH", "")

	got, err := detectModulePath()
	if err != nil {
		t.Fatal(err)
	}
	if got != modules {
		t.Fatalf("expected %s, got %s", modules, got)
	}
}
