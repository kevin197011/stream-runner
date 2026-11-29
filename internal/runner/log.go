// Copyright (c) 2026 kk
//
// This software is released under the MIT License.
// https://opensource.org/licenses/MIT

package runner

import (
	"compress/gzip"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LogKeepDays is how many calendar days of rotated logs to keep (about one month).
const LogKeepDays = 30

var (
	// LogDir is the log directory (override with STREAM_RUNNER_LOG_DIR).
	LogDir = "/var/log/stream-runner"
	// LogFile is the slog log file (override with STREAM_RUNNER_LOG_FILE).
	LogFile = "/var/log/stream-runner/stream.log"
)

// logNow is the clock for day boundaries; tests replace it.
var logNow = time.Now

var (
	logMu         sync.Mutex
	logFile       *os.File
	logOpenedDay  string // local YYYY-MM-DD when logFile was opened
	logLevelName  = "info"
	logFormatName = "text"
)

func localDay(t time.Time) string {
	return t.In(time.Local).Format("2006-01-02")
}

func parseLogLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func parseLogFormat(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "json":
		return "json"
	default:
		return "text"
	}
}

// ApplyLogEnv reads LOG_LEVEL / LOG_FORMAT (kk-aiops style). Defaults: info + text.
func ApplyLogEnv() {
	if v := os.Getenv("LOG_LEVEL"); v != "" {
		logLevelName = strings.ToLower(strings.TrimSpace(v))
	}
	if v := os.Getenv("LOG_FORMAT"); v != "" {
		logFormatName = parseLogFormat(v)
	} else {
		logFormatName = "text"
	}
}

func newLogHandler(w *os.File) slog.Handler {
	opts := &slog.HandlerOptions{Level: parseLogLevel(logLevelName)}
	if logFormatName == "json" {
		return slog.NewJSONHandler(w, opts)
	}
	return slog.NewTextHandler(w, opts)
}

func removeIfExists(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// gzipFile writes path.gz from path, then removes path.
func gzipFile(path string) error {
	in, err := os.Open(path)
	if err != nil {
		return err
	}
	defer in.Close()

	gzPath := path + ".gz"
	out, err := os.OpenFile(gzPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0644)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(out)
	zw.Name = filepath.Base(path)
	if _, err := io.Copy(zw, in); err != nil {
		_ = zw.Close()
		_ = out.Close()
		_ = os.Remove(gzPath)
		return err
	}
	if err := zw.Close(); err != nil {
		_ = out.Close()
		_ = os.Remove(gzPath)
		return err
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(gzPath)
		return err
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return nil
}

// rotateIfNewDay renames path to path.YYYY-MM-DD.gz when openedDay is before today.
// openedDay empty falls back to file mod-day (first open / legacy).
func rotateIfNewDay(path, openedDay string, now time.Time) (bool, error) {
	info, err := os.Stat(path)
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	fileDay := openedDay
	if fileDay == "" {
		fileDay = localDay(info.ModTime())
	}
	today := localDay(now)
	if fileDay == today {
		return false, nil
	}
	dest := path + "." + fileDay
	if err := removeIfExists(dest); err != nil {
		return false, fmt.Errorf("remove existing %s: %w", dest, err)
	}
	if err := removeIfExists(dest + ".gz"); err != nil {
		return false, fmt.Errorf("remove existing %s.gz: %w", dest, err)
	}
	if err := os.Rename(path, dest); err != nil {
		return false, fmt.Errorf("rename %s: %w", path, err)
	}
	if err := gzipFile(dest); err != nil {
		return false, fmt.Errorf("gzip %s: %w", dest, err)
	}
	return true, nil
}

// archiveDaySuffix returns YYYY-MM-DD from stream.log.YYYY-MM-DD or .YYYY-MM-DD.gz.
func archiveDaySuffix(suffix string) (string, bool) {
	suffix = strings.TrimSuffix(suffix, ".gz")
	if _, err := time.ParseInLocation("2006-01-02", suffix, time.Local); err != nil {
		return "", false
	}
	return suffix, true
}

// purgeOldLogs deletes dated rotates older than keepDays and legacy size-based .N files.
func purgeOldLogs(path string, keepDays int, now time.Time) error {
	dir := filepath.Dir(path)
	base := filepath.Base(path)
	prefix := base + "."
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	cutoff := now.In(time.Local).AddDate(0, 0, -keepDays)
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		if !strings.HasPrefix(name, prefix) {
			continue
		}
		suffix := strings.TrimPrefix(name, prefix)
		full := filepath.Join(dir, name)
		if _, err := strconv.Atoi(suffix); err == nil {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
			continue
		}
		dayStr, ok := archiveDaySuffix(suffix)
		if !ok {
			continue
		}
		day, err := time.ParseInLocation("2006-01-02", dayStr, time.Local)
		if err != nil {
			continue
		}
		if day.Before(cutoff) {
			if err := os.Remove(full); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

func reopenAt(path string, now time.Time) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return fmt.Errorf("open log file: %w", err)
	}
	old := logFile
	logFile = f
	logOpenedDay = localDay(now)
	// ponytail: one global log file. Swap then close; an in-flight write during rotate can hit the closed fd.
	slog.SetDefault(slog.New(newLogHandler(f)))
	if old != nil && old != f {
		if err := old.Close(); err != nil {
			slog.Warn("close rotated log", "error", err)
		}
	}
	return nil
}

// SyncLog rotates on local calendar day change, reopens, then purges old dated files.
func SyncLog(path string, forceOpen bool) error {
	logMu.Lock()
	defer logMu.Unlock()
	now := logNow()
	rotated, err := rotateIfNewDay(path, logOpenedDay, now)
	if err != nil {
		return err
	}
	if _, statErr := os.Stat(path); os.IsNotExist(statErr) {
		forceOpen = true
	}
	if rotated || forceOpen {
		if err := reopenAt(path, now); err != nil {
			return err
		}
	}
	if err := purgeOldLogs(path, LogKeepDays, now); err != nil {
		return err
	}
	return nil
}

// InitLog creates the log directory and opens the log file (kk-aiops LOG_* style).
func InitLog() error {
	ApplyLogEnv()
	if err := os.MkdirAll(LogDir, 0755); err != nil {
		return fmt.Errorf("create log directory: %w", err)
	}
	return SyncLog(LogFile, true)
}

// CloseLog closes the slog file handle.
func CloseLog() {
	logMu.Lock()
	defer logMu.Unlock()
	if logFile != nil {
		if err := logFile.Close(); err != nil {
			slog.Warn("close log file", "error", err)
		}
		logFile = nil
		logOpenedDay = ""
	}
}
