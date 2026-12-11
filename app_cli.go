//go:build !windows || !gui

package main

import "context"

func runApp(ctx context.Context, dev bool, browserOverride string) error {
	return run(ctx, dev, browserOverride, nil)
}
