package git

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/fsnotify/fsnotify"
)

// Watcher monitors .git/logs/HEAD, .git/HEAD, packed-refs, and .git/refs/heads (recursively)
// for commit, pull, merge, rebase, or checkout events.
type Watcher struct {
	fw       *fsnotify.Watcher
	events   chan struct{}
	done     chan struct{}
	debounce time.Duration
	once     sync.Once
}

// NewWatcher starts watching gitDir for reflog, HEAD, and branch ref updates.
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
	addDirRecursive(fw, refsHeadsDir)

	w := &Watcher{
		fw:       fw,
		events:   make(chan struct{}, 1),
		done:     make(chan struct{}),
		debounce: debounce,
	}

	go w.loop(gitDir, logsDir, refsHeadsDir)
	return w, nil
}

func addDirRecursive(fw *fsnotify.Watcher, root string) {
	info, err := os.Stat(root)
	if err != nil || !info.IsDir() {
		return
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			_ = fw.Add(path)
		}
		return nil
	})
}

// Events returns a channel that emits whenever Git HEAD/reflog/branch refs change (debounced).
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

func (w *Watcher) loop(gitDir, logsDir, refsHeadsDir string) {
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
	packedRefsFile := filepath.Join(gitDir, "packed-refs")
	logHeadFile := filepath.Join(logsDir, "HEAD")
	cleanRefsHeads := filepath.Clean(refsHeadsDir)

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
			cleanName := filepath.Clean(ev.Name)
			// Watch newly created .git/logs or nested branch folders (e.g. .git/refs/heads/feat/sub).
			if ev.Has(fsnotify.Create) {
				if cleanName == logsDir {
					_ = w.fw.Add(logsDir)
				} else if cleanName == cleanRefsHeads || isUnderDir(cleanName, cleanRefsHeads) {
					addDirRecursive(w.fw, cleanName)
				}
			}
			if isRelevantGitEvent(ev, headFile, packedRefsFile, logHeadFile, cleanRefsHeads) {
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

func isUnderDir(path, dir string) bool {
	prefix := dir + string(filepath.Separator)
	return strings.HasPrefix(path, prefix)
}

func isRelevantGitEvent(ev fsnotify.Event, headFile, packedRefsFile, logHeadFile, refsHeadsDir string) bool {
	if ev.Op == fsnotify.Chmod {
		return false
	}
	clean := filepath.Clean(ev.Name)
	if clean == headFile || clean == packedRefsFile || clean == logHeadFile {
		return true
	}
	if isUnderDir(clean, refsHeadsDir) {
		return true
	}
	return false
}
