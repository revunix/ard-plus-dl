package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/revunix/ard-plus-dl/internal/download"
)

// uploadJob is one queued file transfer. A job with a barrier channel only
// marks the point in the queue and is used by drainUploads.
type uploadJob struct {
	ctx        context.Context
	label      string
	localPath  string
	remotePath string
	onDone     func()
	barrier    chan struct{}
}

// archiveFile queues a finished local file for upload. The download flow does
// not wait for the transfer, so the next episode starts downloading while the
// previous one is still being uploaded. onDone runs only after a successful
// upload and the local deletion.
func (a *App) archiveFile(ctx context.Context, localPath, label string, onDone func()) {
	if a.remote() == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	rel, err := filepath.Rel(a.Manager.DownloadsDir, localPath)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		a.recordUploadFailure(localPath, fmt.Errorf("file is outside the downloads directory"))
		return
	}
	if label == "" {
		label = filepath.Base(localPath)
	}
	a.enqueueUpload(uploadJob{
		ctx:        ctx,
		label:      label,
		localPath:  localPath,
		remotePath: filepath.ToSlash(rel),
		onDone:     onDone,
	})
}

// archiveExisting queues the finished local output of an item, for example
// when a previous run left a file behind because its upload failed.
func (a *App) archiveExisting(ctx context.Context, item download.Item, onDone func()) {
	if a.remote() == nil {
		if onDone != nil {
			onDone()
		}
		return
	}
	path := a.Manager.OutputPath(item)
	if path == "" {
		a.recordUploadFailure(a.Manager.StagingPath(item), fmt.Errorf("existing output not found"))
		return
	}
	label := item.BaseStem
	if label == "" {
		label = filepath.Base(path)
	}
	a.archiveFile(ctx, path, label, onDone)
}

func (a *App) startUploadWorker() {
	a.uploadOnce.Do(func() {
		a.uploadCond = sync.NewCond(&a.uploadMu)
		go a.uploadLoop()
	})
}

func (a *App) enqueueUpload(job uploadJob) {
	a.startUploadWorker()
	// Announce the job before it becomes visible to the worker, so the UI
	// always sees "queued" before "started".
	a.uploadEvent(EventUploadQueued, job, 0, 0, "")
	a.uploadMu.Lock()
	a.uploadQueue = append(a.uploadQueue, job)
	a.uploadCond.Signal()
	a.uploadMu.Unlock()
}

func (a *App) uploadEvent(kind EventKind, job uploadJob, done, total int, message string) {
	if a.UI == nil {
		return
	}
	a.UI.Event(Event{
		Kind:    kind,
		Label:   job.label,
		Path:    job.localPath,
		Remote:  job.remotePath,
		Message: message,
		Done:    done,
		Total:   total,
	})
}

func (a *App) uploadLoop() {
	for {
		a.uploadMu.Lock()
		for len(a.uploadQueue) == 0 {
			a.uploadCond.Wait()
		}
		job := a.uploadQueue[0]
		a.uploadQueue = a.uploadQueue[1:]
		a.uploadMu.Unlock()

		if job.barrier != nil {
			close(job.barrier)
			continue
		}
		remote := a.remote()
		if remote == nil {
			err := fmt.Errorf("no upload destination configured")
			a.recordUploadFailure(job.localPath, err)
			a.uploadEvent(EventUploadFailed, job, 0, 0, err.Error())
			continue
		}
		a.uploadEvent(EventUploadStarted, job, 0, 0, "")
		lastEmit := time.Time{}
		progress := func(done, total int) {
			now := time.Now()
			if done < total && !lastEmit.IsZero() && now.Sub(lastEmit) < 200*time.Millisecond {
				return
			}
			lastEmit = now
			a.uploadEvent(EventUploadProgress, job, done, total, "")
		}
		if err := remote.Put(job.ctx, job.localPath, job.remotePath, progress); err != nil {
			a.recordUploadFailure(job.localPath, err)
			a.uploadEvent(EventUploadFailed, job, 0, 0, err.Error())
			continue
		}
		a.uploadEvent(EventUploadDone, job, 0, 0, "")
		a.logf("Hochgeladen: %s -> %s", job.localPath, job.remotePath)
		if err := a.removeLocalAfterUpload(job.localPath); err != nil {
			a.logf("WARNUNG: lokale Datei nicht gelöscht: %s: %v", job.localPath, err)
		}
		if job.onDone != nil {
			job.onDone()
		}
	}
}

func (a *App) recordUploadFailure(localPath string, err error) {
	a.logf("FEHLER: Upload fehlgeschlagen für %s: %v", localPath, err)
	a.uploadMu.Lock()
	a.uploadErrs = append(a.uploadErrs, fmt.Errorf("%s: %w", filepath.Base(localPath), err))
	a.uploadMu.Unlock()
}

// drainUploads waits until every file queued so far is uploaded (or failed).
// It is called at the end of each URL run, so the process never exits while
// finished episodes are still on their way to the SMB share.
func (a *App) drainUploads() error {
	if a.remote() == nil {
		return nil
	}
	a.startUploadWorker()
	done := make(chan struct{})
	a.uploadMu.Lock()
	a.uploadQueue = append(a.uploadQueue, uploadJob{barrier: done})
	a.uploadCond.Signal()
	a.uploadMu.Unlock()
	<-done

	a.uploadMu.Lock()
	errs := a.uploadErrs
	a.uploadErrs = nil
	a.uploadMu.Unlock()
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%d upload(s) failed (first: %s)", len(errs), errs[0].Error())
}

// removeLocalAfterUpload deletes the uploaded file and prunes empty folders
// below the downloads directory.
func (a *App) removeLocalAfterUpload(path string) error {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		return err
	}
	root := filepath.Clean(a.Manager.DownloadsDir)
	dir := filepath.Dir(path)
	for dir != root {
		rel, err := filepath.Rel(root, dir)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			break
		}
		if err := os.Remove(dir); err != nil {
			break
		}
		dir = filepath.Dir(dir)
	}
	return nil
}
