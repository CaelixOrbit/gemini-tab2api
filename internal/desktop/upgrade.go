package desktop

import (
	"context"
	"errors"
	"fmt"
	"sync"

	"github.com/CaelixOrbit/gemini-tab2api/internal/upgrade"
)

type UpdateStatus struct {
	State   string `json:"state"`
	Percent int    `json:"percent"`
	Version string `json:"version"`
	Error   string `json:"error"`
}

type updateManager struct {
	mu     sync.Mutex
	work   sync.WaitGroup
	ctx    context.Context
	offer  string // Only a validated tag returned by the latest release check.
	status UpdateStatus
	plan   *upgrade.Plan
}

func (s *Session) EnableUpdates(ctx context.Context) {
	s.updates.ctx = ctx
}

func (s *Service) UpdateStatus() UpdateStatus {
	u := &s.session.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.status.State == "" {
		return UpdateStatus{State: "idle"}
	}
	return u.status
}

func (s *Service) StartUpdate() error {
	u := &s.session.updates
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.ctx == nil || u.ctx.Err() != nil {
		return errors.New("请在正式版中安装更新")
	}
	if u.status.State != "" && u.status.State != "failed" {
		return errors.New("已有更新任务")
	}
	if u.offer == "" {
		return errors.New("请先检查是否有新版本")
	}
	u.status = UpdateStatus{State: "downloading", Version: u.offer}
	u.work.Add(1)
	go u.download(u.ctx, u.offer)
	return nil
}

func (u *updateManager) download(ctx context.Context, tag string) {
	defer u.work.Done()
	plan, err := prepareUpdate(ctx, tag, func(state string, percent int) {
		u.mu.Lock()
		u.status.State, u.status.Percent = state, percent
		u.mu.Unlock()
	})
	u.mu.Lock()
	defer u.mu.Unlock()
	if err != nil {
		u.status.State, u.status.Error = "failed", err.Error()
		return
	}
	u.plan = plan
	u.status.State, u.status.Percent = "ready", 100
}

func (s *Service) RestartToUpdate() error {
	u := &s.session.updates
	u.mu.Lock()
	if u.ctx == nil || u.ctx.Err() != nil || u.status.State != "ready" || u.plan == nil {
		u.mu.Unlock()
		return errors.New("更新尚未准备完成")
	}
	u.status.State = "installing"
	plan := u.plan
	u.work.Add(1)
	u.mu.Unlock()

	err := plan.Install()
	if err != nil {
		plan.Discard()
		err = fmt.Errorf("安装更新失败：%w", err)
		u.mu.Lock()
		u.plan = nil
		u.status.State, u.status.Error = "failed", err.Error()
		u.mu.Unlock()
	}
	// Quit can synchronously run the shutdown hook waiting for this task.
	u.work.Done()
	if err == nil {
		s.quit()
	}
	return err
}

// FinishUpdates runs after cancellation. Prevent new work before waiting;
// downloads and installers may still need the same mutex to finish.
func (s *Session) FinishUpdates() *upgrade.Plan {
	u := &s.updates
	u.mu.Lock()
	u.ctx = nil
	u.mu.Unlock()
	u.work.Wait()
	if u.status.State == "installing" {
		return u.plan
	}
	if u.plan != nil {
		u.plan.Discard()
	}
	return nil
}
