package desktop

import "errors"

// ProfileClearRequests is consumed only by the supervisor while Chromium is running.
func (s *Session) ProfileClearRequests() <-chan chan error {
	return s.profileClear
}

func (s *Service) ClearBrowserProfile() error {
	// Never queue a second destructive request during cleanup, startup or shutdown.
	result := make(chan error, 1)
	select {
	case s.session.profileClear <- result:
		return <-result
	default:
		return errors.New("浏览器当前不可用或正在重启，请稍后再试")
	}
}
