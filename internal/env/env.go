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
	AppDirName      = "GeminiTab2API"
)

type Env struct {
	Mode         string
	IsDev        bool
	DefaultPort  int
	DataDir      string
	ConfigPath   string
	DBPath       string
	ExtensionDir string
	ProfilesDir  string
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
	dir := filepath.Join(root, AppDirName, mode)
	return Env{
		Mode:         mode,
		IsDev:        dev,
		DefaultPort:  port,
		DataDir:      dir,
		ConfigPath:   filepath.Join(dir, "config.json"),
		DBPath:       filepath.Join(dir, "state.sqlite3"),
		ExtensionDir: filepath.Join(dir, "extension"),
		ProfilesDir:  filepath.Join(dir, "profiles"),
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

func (e Env) ProfileDir(browser string) string {
	return filepath.Join(e.ProfilesDir, browser)
}

func (e Env) EnsureDirs() error {
	for _, dir := range []string{e.DataDir, e.ExtensionDir, e.ProfilesDir} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			return err
		}
	}
	return nil
}
