//go:build linux

package upgrade

import (
	"archive/tar"
	"compress/gzip"
	"errors"
	"io"
	"os"

	"golang.org/x/sys/unix"
)

func (p *Plan) unpack(archive string) error {
	f, err := os.Open(archive)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		if h.Name != binaryName {
			continue
		}
		if found || h.Typeflag != tar.TypeReg || h.Size <= 0 || h.Size > 512<<20 {
			return errors.New("归档中的可执行文件无效")
		}
		if err := copyProgram(p.staged, tr); err != nil {
			return err
		}
		found = true
	}
	if !found {
		return errors.New("归档缺少 " + binaryName)
	}
	_, err = io.Copy(io.Discard, gz)
	return err
}

func (p *Plan) replace() error {
	return unix.Renameat2(unix.AT_FDCWD, p.staged, unix.AT_FDCWD, p.target, unix.RENAME_EXCHANGE)
}
