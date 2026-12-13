//go:build !windows

package browser

type browserWindows struct{}

func (b *ManagedBrowser) MainClosed() bool { return false }

func (b *ManagedBrowser) StartOffscreen() {}

func (b *ManagedBrowser) HideMain() bool { return false }

func (b *ManagedBrowser) ShowMain() bool { return false }

func (b *ManagedBrowser) stopOffscreen() {}
