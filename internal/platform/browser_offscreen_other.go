//go:build !windows

package platform

type browserWindows struct{}

func (b *ManagedBrowser) StartOffscreen() {}

func (b *ManagedBrowser) HideMain() bool { return false }

func (b *ManagedBrowser) ShowMain() bool { return false }

func (b *ManagedBrowser) stopOffscreen() {}
