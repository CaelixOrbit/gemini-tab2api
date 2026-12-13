package storage

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

type BridgeBootstrap struct {
	Protocol   int    `json:"protocol"`
	Env        string `json:"env"`
	InstanceID string `json:"instanceId"`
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
	raw, err := fs.ReadFile(assets, "manifest.json")
	if err != nil {
		return err
	}
	var manifest map[string]json.RawMessage
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return err
	}
	var background map[string]string
	if err := json.Unmarshal(manifest["background"], &background); err != nil {
		return err
	}
	worker := background["service_worker"]
	script, err := fs.ReadFile(assets, worker)
	if err != nil {
		return err
	}
	// A stable worker URL can keep an earlier MV3 registration across restarts.
	digest := sha256.Sum256(script)
	name := fmt.Sprintf("background-%x.js", digest[:8])
	background["service_worker"] = name
	manifest["background"], err = json.Marshal(background)
	if err != nil {
		return err
	}
	word := binary.BigEndian.Uint16
	version := fmt.Sprintf("%d.%d.%d.%d", word(digest[:2])|1, word(digest[2:4]), word(digest[4:6]), word(digest[6:8]))
	manifest["version"], err = json.Marshal(version)
	if err != nil {
		return err
	}
	if err := fs.WalkDir(assets, ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == "manifest.json" {
			return nil
		}
		if path == worker {
			return os.WriteFile(filepath.Join(extDir, name), script, 0600)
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
	if err := writeJSON(filepath.Join(extDir, "bridge-bootstrap.json"), bootstrap); err != nil {
		return err
	}
	return writeJSON(filepath.Join(extDir, "manifest.json"), manifest)
}
