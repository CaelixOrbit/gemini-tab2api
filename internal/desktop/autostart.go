package desktop

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	"github.com/CaelixOrbit/gemini-tab2api/internal/env"
)

func loginCommand(mode string) ([]string, error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, errors.New("无法获取当前程序路径")
	}
	for _, part := range strings.Split(filepath.ToSlash(exe), "/") {
		if strings.HasPrefix(part, "go-build") || part == "AppTranslocation" {
			return nil, errors.New("临时运行路径无法用于开机自启，请从固定位置运行构建好的程序")
		}
	}
	args := []string{exe}
	if mode == env.ModeDev {
		args = append(args, "--dev")
	}
	return args, nil
}
