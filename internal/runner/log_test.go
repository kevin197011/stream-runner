// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"bytes"
	"compress/gzip"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLogRotateByOpenedDayGzip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stream.log")
	prev := slog.Default()
	prevNow := logNow
	t.Cleanup(func() {
		slog.SetDefault(prev)
		logNow = prevNow
		logMu.Lock()
		if logFile != nil {
			_ = logFile.Close()
			logFile = nil
			logOpenedDay = ""
		}
		logMu.Unlock()
	})

	yesterday := time.Date(2026, 11, 10, 15, 0, 0, 0, time.Local)
	today := time.Date(2026, 11, 11, 9, 0, 0, 0, time.Local)
	logNow = func() time.Time { return yesterday }

	if err := SyncLog(path, true); err != nil {
		t.Fatal(err)
	}
	slog.Info("old-day")
	if err := os.Chtimes(path, today, today); err != nil {
		t.Fatal(err)
	}

	logNow = func() time.Time { return today }
	if err := SyncLog(path, false); err != nil {
		t.Fatal(err)
	}
	plain := path + ".2026-11-10"
	archived := plain + ".gz"
	if _, err := os.Stat(plain); !os.IsNotExist(err) {
		t.Fatalf("plain archive should be gone after gzip, err=%v", err)
	}
	f, err := os.Open(archived)
	if err != nil {
		t.Fatalf("expected gzip archive %s: %v", archived, err)
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		t.Fatal(err)
	}
	defer zr.Close()
	oldBody, err := io.ReadAll(zr)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(oldBody, []byte("old-day")) {
		t.Fatalf("archive missing old content: %s", oldBody)
	}

	slog.Info("after-rotate")
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(body, []byte("after-rotate")) {
		t.Fatalf("new log missing marker: %s", body)
	}
}

func TestLogPurgeOlderThanKeepDays(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "stream.log")
	prev := slog.Default()
	prevNow := logNow
	t.Cleanup(func() {
		slog.SetDefault(prev)
		logNow = prevNow
		logMu.Lock()
		if logFile != nil {
			_ = logFile.Close()
			logFile = nil
			logOpenedDay = ""
		}
		logMu.Unlock()
	})

	now := time.Date(2026, 11, 11, 12, 0, 0, 0, time.Local)
	logNow = func() time.Time { return now }

	keep := path + ".2026-10-20.gz"
	dropPlain := path + ".2026-10-01"
	dropGz := path + ".2026-09-15.gz"
	legacy := path + ".3"
	for _, p := range []string{keep, dropPlain, dropGz, legacy} {
		if err := os.WriteFile(p, []byte("x\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := SyncLog(path, true); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(keep); err != nil {
		t.Fatalf("recent archive should remain: %v", err)
	}
	if _, err := os.Stat(dropPlain); !os.IsNotExist(err) {
		t.Fatalf("old plain archive should be removed, err=%v", err)
	}
	if _, err := os.Stat(dropGz); !os.IsNotExist(err) {
		t.Fatalf("old gzip archive should be removed, err=%v", err)
	}
	if _, err := os.Stat(legacy); !os.IsNotExist(err) {
		t.Fatalf("legacy numbered log should be removed, err=%v", err)
	}
}

func TestApplyLogEnvDefaultsText(t *testing.T) {
	t.Setenv("LOG_LEVEL", "")
	t.Setenv("LOG_FORMAT", "")
	logLevelName, logFormatName = "info", "text"
	ApplyLogEnv()
	if parseLogFormat(logFormatName) != "text" {
		t.Fatal("default format should be text")
	}
	t.Setenv("LOG_FORMAT", "json")
	t.Setenv("LOG_LEVEL", "debug")
	ApplyLogEnv()
	if logFormatName != "json" || parseLogLevel(logLevelName) != slog.LevelDebug {
		t.Fatalf("got format=%q level=%q", logFormatName, logLevelName)
	}
	if !strings.EqualFold(logLevelName, "debug") {
		t.Fatal(logLevelName)
	}
}
