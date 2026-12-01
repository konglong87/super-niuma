package artifact

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
)

// snapshotPath is <scope>/<task_id>/attempts/<attempt>/<sha256>/<path>. The
// content hash segment keeps two different contents written to one path by one
// attempt from overwriting each other's snapshot.
func snapshotPath(scope, taskID string, attempt int, sha, p string) string {
	return filepath.FromSlash(path.Join(scope, taskID, "attempts", strconv.Itoa(attempt), sha, p))
}

// readWorkFile reads rel from the working tree through an os.Root. Symlinks
// anywhere on the path are refused, and the file must still match its receipt
// size. It never reads more than max bytes.
func readWorkFile(ctx context.Context, workRoot, rel string, want, max int64) ([]byte, error) {
	root, err := os.OpenRoot(workRoot)
	if err != nil {
		return nil, ErrInvalid
	}
	defer root.Close()
	last, err := lstatChain(root, filepath.FromSlash(rel))
	if err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	f, err := root.Open(filepath.FromSlash(rel))
	if err != nil {
		return nil, ErrChanged
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(last, opened) {
		return nil, ErrChanged
	}
	if opened.Size() != want {
		return nil, ErrChanged
	}
	data, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return nil, ErrUnavailable
	}
	if int64(len(data)) != want {
		return nil, ErrChanged
	}
	return data, nil
}

// lstatChain refuses a symlink or a non-directory at any parent, and a
// non-regular final component. A missing component means the file changed.
func lstatChain(root *os.Root, rel string) (os.FileInfo, error) {
	parts := strings.Split(rel, string(filepath.Separator))
	var info os.FileInfo
	for i := range parts {
		var err error
		info, err = root.Lstat(filepath.Join(parts[:i+1]...))
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrChanged
		}
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			return nil, ErrInvalid
		}
		if i < len(parts)-1 && !info.IsDir() || i == len(parts)-1 && !info.Mode().IsRegular() {
			return nil, ErrInvalid
		}
	}
	return info, nil
}

func (s *Service) writeSnapshot(ctx context.Context, rel string, data []byte) error {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return ErrUnavailable
	}
	defer root.Close()
	dir := filepath.Dir(rel)
	if err = ensurePrivateDirs(root, dir); err != nil {
		return ErrUnavailable
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	var nonce [8]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return ErrUnavailable
	}
	tmp := filepath.Join(dir, ".tmp-"+hex.EncodeToString(nonce[:]))
	f, err := root.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, fileMode)
	if err != nil {
		return ErrUnavailable
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = root.Rename(tmp, rel)
	}
	if err != nil {
		_ = root.Remove(tmp)
		return ErrUnavailable
	}
	// Make the new directory entries durable before a record may point at them.
	for d := dir; ; d = filepath.Dir(d) {
		if err = syncDir(root, d); err != nil {
			return ErrUnavailable
		}
		if d == "." {
			return nil
		}
	}
}

func syncDir(root *os.Root, dir string) error {
	d, err := root.Open(dir)
	if err != nil {
		return err
	}
	err = d.Sync()
	if closeErr := d.Close(); err == nil {
		err = closeErr
	}
	return err
}

// ensurePrivateDirs creates every component with mode 0700 and refuses
// symlinks, so the tree below the snapshot directory stays private.
func ensurePrivateDirs(root *os.Root, dir string) error {
	parts := strings.Split(dir, string(filepath.Separator))
	for i := range parts {
		p := filepath.Join(parts[:i+1]...)
		if err := root.Mkdir(p, directoryMode); err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		info, err := root.Lstat(p)
		if err != nil || !info.IsDir() {
			return ErrUnavailable
		}
		if info.Mode().Perm() != directoryMode {
			if err = root.Chmod(p, directoryMode); err != nil {
				return err
			}
		}
	}
	return nil
}

// readSnapshot reads one snapshot file. Any problem with the stored file is an
// integrity failure, because a record is only written after its snapshot.
func (s *Service) readSnapshot(ctx context.Context, rel string, want int64) ([]byte, error) {
	root, err := os.OpenRoot(s.dir)
	if err != nil {
		return nil, ErrUnavailable
	}
	defer root.Close()
	last, err := lstatChain(root, rel)
	if err != nil {
		return nil, ErrTampered
	}
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	f, err := root.Open(rel)
	if err != nil {
		return nil, ErrTampered
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(last, opened) || opened.Size() != want || want > s.maxBytes {
		return nil, ErrTampered
	}
	data, err := io.ReadAll(io.LimitReader(f, want+1))
	if err != nil || int64(len(data)) != want {
		return nil, ErrTampered
	}
	return data, nil
}
