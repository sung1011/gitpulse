package git

import (
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher monitors .git/logs/HEAD and .git/HEAD for commit, pull, merge, rebase, or checkout events.
type Watcher struct {
	fw       *fsnotify.Watcher
	events   chan struct{}
	done     chan struct{}
	debounce time.Duration
	once     sync.Once
}

// NewWatcher starts watching gitDir for reflog and HEAD updates.
func NewWatcher(gitDir string, debounce time.Duration) (*Watcher, error) {
	fw, err := fsnotify.NewWatcher()
	if err != nil {
		return nil, err
	}
	if debounce <= 0 {
		debounce = 300 * time.Millisecond
	}

	// Always watch .git directory for HEAD / packed-refs / logs creation.
	if err := fw.Add(gitDir); err != nil {
		_ = fw.Close()
		return nil, err
	}

	logsDir := filepath.Join(gitDir, "logs")
	if info, err := os.Stat(logsDir); err == nil && info.IsDir() {
		_ = fw.Add(logsDir)
	}
	refsHeadsDir := filepath.Join(gitDir, "refs", "heads")
	if info, err := os.Stat(refsHeadsDir); err == nil && info.IsDir() {
		_ = fw.Add(refsHeadsDir)
	}

	w := &Watcher{
		fw:       fw,
		events:   make(chan struct{}, 1),
		done:     make(chan struct{}),
		debounce: debounce,
	}

	go w.loop(gitDir, logsDir)
	return w, nil
}

// Events returns a channel that emits whenever Git HEAD/reflog changes (debounced).
func (w *Watcher) Events() <-chan struct{} {
	return w.events
}

// Close stops the watcher and releases OS resources.
func (w *Watcher) Close() error {
	var err error
	w.once.Do(func() {
		close(w.done)
		err = w.fw.Close()
	})
	return err
}

func (w *Watcher) loop(gitDir, logsDir string) {
	var timer *time.Timer
	var timerC <-chan time.Time

	resetTimer := func() {
		if timer == nil {
			timer = time.NewTimer(w.debounce)
			timerC = timer.C
		} else {
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(w.debounce)
		}
	}

	headFile := filepath.Join(gitDir, "HEAD")
	logHeadFile := filepath.Join(logsDir, "HEAD")

	for {
		select {
		case <-w.done:
			if timer != nil {
				timer.Stop()
			}
			return
		case ev, ok := <-w.fw.Events:
			if !ok {
				return
			}
			// If .git/logs was just created (fresh repo's first commit), start watching it.
			if ev.Name == logsDir && ev.Has(fsnotify.Create) {
				_ = w.fw.Add(logsDir)
			}
			if isRelevantGitEvent(ev, headFile, logHeadFile, filepath.Join(gitDir, "refs", "heads")) {
				resetTimer()
			}
		case _, ok := <-w.fw.Errors:
			if !ok {
				return
			}
		case <-timerC:
			timerC = nil
			timer = nil
			select {
			case w.events <- struct{}{}:
			default:
			}
		}
	}
}

func isRelevantGitEvent(ev fsnotify.Event, headFile, logHeadFile, refsHeadsDir string) bool {
	if ev.Op == fsnotify.Chmod {
		return false
	}
	clean := filepath.Clean(ev.Name)
	if clean == headFile || clean == logHeadFile {
		return true
	}
	if filepath.Dir(clean) == refsHeadsDir {
		return true
	}
	return false
}
