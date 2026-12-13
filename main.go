//go:build (windows || darwin || linux) && !ios && !android

package main

import (
	"context"
	"embed"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/CaelixOrbit/gemini-tab2api/internal/app"
)

//go:embed all:frontend/dist all:extension/.output/chrome-mv3
var bundles embed.FS

//go:embed build/appicon.png
var desktopIcon []byte

//go:embed assets/tray/default.png
var trayDefaultIcon []byte

//go:embed assets/tray/ready.png
var trayReadyIcon []byte

//go:embed assets/tray/warning.png
var trayWarningIcon []byte

//go:embed assets/tray/error.png
var trayErrorIcon []byte

func main() {
	var dev bool
	if !productionBuild {
		flag.BoolVar(&dev, "dev", false, "use the isolated development environment")
	}
	version := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *version {
		fmt.Println(app.Version)
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	frontend, err := fs.Sub(bundles, "frontend/dist")
	if err != nil {
		log.Fatal(err)
	}
	extension, err := fs.Sub(bundles, "extension/.output/chrome-mv3")
	if err != nil {
		log.Fatal(err)
	}
	if err := app.Run(ctx, dev, app.Assets{
		Production: productionBuild, Frontend: frontend, Extension: extension, Icon: desktopIcon,
		Tray: app.TrayIcons{Default: trayDefaultIcon, Ready: trayReadyIcon, Warning: trayWarningIcon, Error: trayErrorIcon},
	}); err != nil {
		log.Fatal(err)
	}
}
