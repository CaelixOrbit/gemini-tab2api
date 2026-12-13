package env

import (
	"os"
	"path/filepath"
	"runtime"
)

const (
	ModeProd        = "prod"
	ModeDev         = "dev"
	DefaultPortProd = 18765
	DefaultPortDev  = 28765
)

type Env struct {
	Mode         string
	DefaultPort  int
	DataDir      string
	ConfigPath   string
	DBPath       string
	ExtensionDir string
	ProfileDir   string
	LockName     string
}

func Resolve(dev bool) (Env, error) {
	root, err := userDataDir()
	if err != nil {
		return Env{}, err
	}
	mode, port := ModeProd, DefaultPortProd
	if dev {
		mode, port = ModeDev, DefaultPortDev
	}
	dir, err := filepath.Abs(dataDir(root, mode))
	if err != nil {
		return Env{}, err
	}
	return Env{
		Mode:         mode,
		DefaultPort:  port,
		DataDir:      dir,
		ConfigPath:   filepath.Join(dir, "config.json"),
		DBPath:       filepath.Join(dir, "state.sqlite3"),
		ExtensionDir: filepath.Join(dir, "extension"),
		ProfileDir:   filepath.Join(dir, "profile"),
		LockName:     `Local\gemini-tab2api-` + mode,
	}, nil
}

func userDataDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if dir := os.Getenv("LOCALAPPDATA"); dir != "" {
			return dir, nil
		}
		if dir, err := os.UserCacheDir(); err == nil {
			return dir, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local"), nil
	case "darwin":
		return os.UserConfigDir()
	default:
		if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
			return dir, nil
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, ".local", "share"), nil
	}
}

func dataDir(root, mode string) string {
	return filepath.Join(root, "GeminiTab2API", mode)
}

// UseSnapDirs places browser files within the Chromium snap's readable tree.
func (e *Env) UseSnapDirs() error {
	home, err := os.UserHomeDir()
	if err != nil {
		return err
	}
	shared := dataDir(filepath.Join(home, "snap", "chromium", "common"), e.Mode)
	e.ExtensionDir = filepath.Join(shared, "extension")
	e.ProfileDir = filepath.Join(shared, "profile")
	return nil
}
