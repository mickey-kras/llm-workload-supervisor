package lock

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/mickey-kras/llm-workload-supervisor/internal/platform"
)

type File struct {
	mu   sync.Mutex
	file *os.File
}

// TryAcquire takes an exclusive lock without waiting for active proxies.
func TryAcquire(path string) (*File, error) {
	return acquire(path, false)
}

func acquire(path string, shared bool) (*File, error) {
	if path == "" {
		return nil, errors.New("lock path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	file, err := platform.OpenLockFile(path)
	if err != nil {
		return nil, fmt.Errorf("open lock: %w", err)
	}
	if err := platform.TryLock(file, shared); err != nil {
		file.Close()
		return nil, fmt.Errorf("acquire lock: %w", err)
	}
	return &File{file: file}, nil
}

func (f *File) Close() error {
	if f == nil {
		return nil
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.file == nil {
		return nil
	}
	unlockErr := platform.Unlock(f.file)
	closeErr := f.file.Close()
	f.file = nil
	return errors.Join(unlockErr, closeErr)
}

// AcquireContext waits for a cross-process request gate until ctx is canceled.
// Each acquisition has its own descriptor so concurrent readers release only
// their own shared lock.
func AcquireContext(ctx context.Context, path string, shared bool) (*File, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		gate, err := acquire(path, shared)
		if err == nil {
			return gate, nil
		}
		if !platform.WouldBlock(err) {
			return nil, err
		}
		timer := time.NewTimer(10 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
