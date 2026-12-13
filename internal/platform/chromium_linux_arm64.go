package platform

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
)

func distributionID() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		data, _ = os.ReadFile("/usr/lib/os-release")
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if id, ok := strings.CutPrefix(line, "ID="); ok {
			return strings.Trim(id, "\"'")
		}
	}
	return ""
}

func ChromiumPath(_ string) (string, error) {
	// Ubuntu can retain a chromium-browser transition script without the snap.
	for _, name := range []string{"chromium", "/snap/bin/chromium", "chromium-browser"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if name == "chromium-browser" && distributionID() == "ubuntu" {
			f, err := os.Open(path)
			if err != nil {
				continue
			}
			data, _ := io.ReadAll(io.LimitReader(f, 8192))
			f.Close()
			if strings.Contains(string(data), "/snap/bin/chromium") {
				continue
			}
		}
		return path, nil
	}
	return "", nil
}

func InstallChromium(ctx context.Context, _ string, _ func(int)) error {
	if path, _ := ChromiumPath(""); path != "" {
		return nil
	}
	var args []string
	switch distributionID() {
	case "debian":
		args = []string{"/usr/bin/apt-get", "install", "-y", "chromium"}
	case "ubuntu":
		args = []string{"/usr/bin/snap", "install", "chromium"}
	case "fedora":
		args = []string{"/usr/bin/dnf", "install", "-y", "chromium"}
	case "arch", "archarm":
		args = []string{"/usr/bin/pacman", "-S", "--needed", "--noconfirm", "chromium"}
	default:
		return errors.New("当前发行版不支持自动安装，请手动安装 Chromium 后重试")
	}
	const pkexec = "/usr/bin/pkexec"
	for _, path := range []string{pkexec, args[0]} {
		if _, err := exec.LookPath(path); err != nil {
			return fmt.Errorf("找不到 %s，请手动安装 Chromium 后重试", path)
		}
	}
	err := exec.CommandContext(ctx, pkexec, args...).Run()
	if err == nil {
		return nil
	}
	if exit, ok := err.(*exec.ExitError); ok && exit.ExitCode() == 126 {
		return errors.New("已取消安装 Chromium，可重试")
	}
	return fmt.Errorf("系统安装 Chromium 失败，请重试或手动安装 (%w)", err)
}
