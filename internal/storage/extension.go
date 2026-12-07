package storage

import (
	"io/fs"
	"os"
	"path/filepath"
)

type BridgeBootstrap struct {
	Protocol   int    `json:"protocol"`
	Env        string `json:"env"`
	InstanceID string `json:"instanceId"`
	ProfileID  string `json:"profileId"`
	WSURL      string `json:"wsUrl"`
	PairingKey string `json:"pairingKey"`
}

func NewPairingKey() (string, error) {
	return randomHex(32)
}

func SyncExtension(extDir string, assets fs.FS, bootstrap BridgeBootstrap) error {
	if err := os.MkdirAll(extDir, 0700); err != nil {
		return err
	}
	if err := fs.WalkDir(assets, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		target := filepath.Join(extDir, filepath.FromSlash(path))
		if entry.IsDir() {
			return os.MkdirAll(target, 0700)
		}
		data, err := fs.ReadFile(assets, path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, 0600)
	}); err != nil {
		return err
	}
	return writeJSON(filepath.Join(extDir, "bridge-bootstrap.json"), bootstrap)
}
