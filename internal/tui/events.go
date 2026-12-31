package tui

import (
	"time"

	"github.com/revunix/ard-plus-dl/internal/app"
)

// applyEvent folds one app event into the queue and the log.
func (m *Model) applyEvent(event app.Event) {
	switch event.Kind {
	case app.EventLog:
		m.appendLog(event.Message)
	case app.EventQueued:
		m.jobs = append(m.jobs, job{
			label:     event.Label,
			path:      event.Path,
			status:    "wartet",
			startedAt: time.Now(),
			episodeID: event.EpisodeID,
			seriesID:  m.downloadSeriesID,
		})
	case app.EventProgress:
		if index := m.jobIndex(event.Label); index >= 0 && !terminalJobStatus(m.jobs[index].status) {
			current := &m.jobs[index]
			now := time.Now()
			// The time per segment of the last update is the best guess for
			// the speed of the download.
			if !current.updatedAt.IsZero() && event.Done > current.lastDone {
				elapsed := now.Sub(current.updatedAt)
				if elapsed > 0 {
					current.perSegment = elapsed / time.Duration(event.Done-current.lastDone)
				}
			}
			current.done = event.Done
			current.total = event.Total
			current.status = "lädt"
			current.updatedAt = now
			current.lastDone = event.Done
			if event.EpisodeID != "" {
				current.episodeID = event.EpisodeID
			}
		}
	case app.EventDone:
		if index := m.jobIndex(event.Label); index >= 0 && !terminalJobStatus(m.jobs[index].status) {
			current := &m.jobs[index]
			current.status = "fertig"
			if event.Path != "" {
				current.path = event.Path
			}
			if event.EpisodeID != "" {
				current.episodeID = event.EpisodeID
			}
		}
	case app.EventFailed:
		if index := m.jobIndex(event.Label); index >= 0 && !terminalJobStatus(m.jobs[index].status) {
			m.jobs[index].status = "fehlgeschlagen"
		} else if event.Message != "" {
			m.appendLog("FEHLER: " + event.Message)
		}
	case app.EventSkipped:
		if event.Label != "" {
			m.appendLog("Übersprungen: " + event.Label)
		} else {
			m.appendLog(event.Message)
		}
	case app.EventUploadQueued:
		m.uploads = append(m.uploads, uploadEntry{
			label:     event.Label,
			path:      event.Path,
			remote:    event.Remote,
			status:    "wartet",
			startedAt: time.Now(),
		})
	case app.EventUploadStarted:
		if index := m.uploadIndex(event.Path, event.Label); index >= 0 {
			current := &m.uploads[index]
			current.status = "lädt"
			current.startedAt = time.Now()
			if event.Remote != "" {
				current.remote = event.Remote
			}
		}
	case app.EventUploadProgress:
		if index := m.uploadIndex(event.Path, event.Label); index >= 0 {
			current := &m.uploads[index]
			if current.status == "wartet" {
				current.status = "lädt"
				current.startedAt = time.Now()
			}
			current.done = event.Done
			current.total = event.Total
			if event.Remote != "" {
				current.remote = event.Remote
			}
		}
	case app.EventUploadDone:
		if index := m.uploadIndex(event.Path, event.Label); index >= 0 {
			current := &m.uploads[index]
			current.status = "fertig"
			if current.total > 0 {
				current.done = current.total
			}
		}
	case app.EventUploadFailed:
		if index := m.uploadIndex(event.Path, event.Label); index >= 0 {
			current := &m.uploads[index]
			current.status = "fehlgeschlagen"
			current.err = event.Message
		}
	}
}

// jobIndex resolves the job an event belongs to: the last job with a matching
// label, or -1 when the event carries no label or none matches.
func (m *Model) jobIndex(label string) int {
	if label == "" {
		return -1
	}
	for index := len(m.jobs) - 1; index >= 0; index-- {
		if m.jobs[index].label == label {
			return index
		}
	}
	return -1
}

// uploadIndex resolves the upload an event belongs to by its local path, or
// by its label when no path matches.
func (m *Model) uploadIndex(path, label string) int {
	if path != "" {
		for index := len(m.uploads) - 1; index >= 0; index-- {
			if m.uploads[index].path == path {
				return index
			}
		}
	}
	if label != "" {
		for index := len(m.uploads) - 1; index >= 0; index-- {
			if m.uploads[index].label == label {
				return index
			}
		}
	}
	return -1
}

// terminalJobStatus reports whether a job has already reached a final state.
func terminalJobStatus(status string) bool {
	return status == "fertig" || status == "fehlgeschlagen" || status == "gelöscht"
}

func (m *Model) appendLog(line string) {
	if line == "" {
		return
	}
	m.log = append(m.log, line)
	if len(m.log) > 200 {
		m.log = m.log[len(m.log)-200:]
	}
	m.remember(line)
}

// historyEntry is one line of the protocol with the moment it came in.
type historyEntry struct {
	at   time.Time
	text string
}

// remember keeps a message for the protocol box. Unlike the log of a
// download, the protocol lasts for the whole session.
func (m *Model) remember(line string) {
	if line == "" {
		return
	}
	m.history = append(m.history, historyEntry{at: time.Now(), text: line})
	if len(m.history) > 200 {
		m.history = m.history[len(m.history)-200:]
	}
}
