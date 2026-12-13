//go:build darwin

package upgrade

import (
	"archive/zip"
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func (p *Plan) unpack(archive string) error {
	archive, err := filepath.Abs(archive)
	if err != nil {
		return err
	}
	z, err := zip.OpenReader(archive)
	if err != nil {
		return err
	}
	defer z.Close()
	var size uint64
	for _, item := range z.File {
		name := strings.TrimSuffix(item.Name, "/")
		root, _, _ := strings.Cut(name, "/")
		if !fs.ValidPath(name) || (root != filepath.Base(p.staged) && root != "__MACOSX") ||
			(!item.Mode().IsRegular() && !item.Mode().IsDir()) || item.UncompressedSize64 > (512<<20)-size {
			return errors.New("更新包包含意外的应用文件")
		}
		size += item.UncompressedSize64
	}
	if err := exec.Command("/usr/bin/ditto", "-x", "-k", archive, p.dir).Run(); err != nil {
		return err
	}
	if err := exec.Command("/usr/bin/codesign", "--verify", "--strict", p.staged).Run(); err != nil {
		return errors.New("应用签名校验失败")
	}
	return nil
}

func (p *Plan) replace() error {
	return unix.RenamexNp(p.staged, p.target, unix.RENAME_SWAP)
}
