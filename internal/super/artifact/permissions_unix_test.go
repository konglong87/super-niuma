//go:build unix

package artifact

import (
	"context"
	"io/fs"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSnapshotPermissions(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	if _, err := f.svc.Register(ctx, f.input(f.write(t, "deep/er/file.txt", "x"))); err != nil {
		t.Fatal(err)
	}
	files := 0
	err := filepath.WalkDir(f.snapshot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		want := fs.FileMode(0o700)
		if !d.IsDir() {
			want = 0o600
			files++
		}
		if info.Mode().Perm() != want {
			t.Errorf("%s has mode %v, want %v", p, info.Mode().Perm(), want)
		}
		return nil
	})
	if err != nil || files != 1 {
		t.Fatalf("walk: %v, files=%d (temporary files must not remain)", err, files)
	}
}
