//go:build !windows

package platform

func (b *ManagedBrowser) StartOffscreen() {}

func (b *ManagedBrowser) HideMain() {}

func (b *ManagedBrowser) ShowMain() {}

func (b *ManagedBrowser) stopOffscreen() {}
