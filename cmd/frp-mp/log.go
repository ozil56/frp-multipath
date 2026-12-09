package main

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
)

type workerLog struct {
	path      string
	file      *os.File
	logger    *slog.Logger
	lastError string
	paths     map[string]string
}

func (l *workerLog) use(path string) error {
	if path == l.path {
		return nil
	}
	var f *os.File
	if path != "" {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		var err error
		f, err = os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600)
		if err != nil {
			return err
		}
	}
	l.close()
	if f != nil {
		*l = workerLog{path: path, file: f, logger: slog.New(slog.NewTextHandler(f, nil)), paths: map[string]string{}}
		l.logger.Info("FRP multipath started logging", "version", releaseVersion, "pid", os.Getpid())
	}
	return nil
}

func (l *workerLog) close() {
	if l.file != nil {
		l.logger.Info("FRP multipath stopped logging")
		_ = l.file.Close()
	}
	*l = workerLog{}
}

func (l *workerLog) report(g *generation, failure error) {
	if l.logger == nil {
		return
	}
	if failure == nil {
		l.lastError = ""
	} else if failure.Error() != l.lastError {
		l.lastError = failure.Error()
		l.logger.Warn("configuration could not be applied", "error", failure)
	}
	if g == nil {
		return
	}
	for _, t := range g.targets {
		ready := t.paths.Ready()
		paths := strings.Join(ready, ", ")
		phase := t.ep.phase()
		status := phase + " " + paths
		if prev, found := l.paths[t.config.Name]; found && prev == status {
			continue
		}
		l.paths[t.config.Name] = status
		l.logger.Info("relay status changed", "target", t.config.Name, "phase", phase, "ready", len(ready), "paths", paths)
	}
}
