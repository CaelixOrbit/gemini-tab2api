//go:build darwin || linux

package upgrade

import "os/exec"

// The atomic exchange leaves the original in the staging directory.
func (p *Plan) rollback() error          { return p.replace() }
func (p *Plan) prepareCleanup(*exec.Cmd) {}
func Cleanup()                           {}
