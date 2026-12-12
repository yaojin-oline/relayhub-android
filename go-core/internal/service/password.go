package service

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"relayhub/internal/model"
	"relayhub/internal/secure"
)

type PasswordChangeResult struct {
	SiteID      int64  `json:"site_id"`
	SiteName    string `json:"site_name"`
	OK          bool   `json:"ok"`
	Message     string `json:"message"`
	NewPassword string `json:"new_password,omitempty"`
	DryRun      bool   `json:"dry_run"`
}

func (m *Manager) ChangePasswords(ctx context.Context, ids []int64, dryRun bool) ([]PasswordChangeResult, error) {
	settings := m.Settings()
	if !settings.PasswordChangeEnabled {
		return nil, errors.New("批量改密功能默认关闭，请先在设置中开启")
	}
	if len(ids) == 0 {
		return nil, errors.New("请选择要改密的站点")
	}
	// De-duplicate while keeping the user's selection order.
	seen := map[int64]bool{}
	unique := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		unique = append(unique, id)
	}
	if len(unique) == 0 {
		return nil, errors.New("请选择要改密的站点")
	}
	concurrency := settings.SyncConcurrency
	if concurrency <= 0 || concurrency > 4 {
		concurrency = 4
	}
	results := make([]PasswordChangeResult, len(unique))
	sem := make(chan struct{}, concurrency)
	var wg sync.WaitGroup
	for i, id := range unique {
		wg.Add(1)
		go func(i int, id int64) {
			defer wg.Done()
			result := PasswordChangeResult{SiteID: id, DryRun: dryRun}
			site, err := m.store.GetSite(ctx, id)
			if err != nil || site == nil {
				result.Message = "站点不存在"
				results[i] = result
				return
			}
			result.SiteName = site.Name
			if result.SiteName == "" {
				result.SiteName = site.Domain
			}
			newPassword, err := secure.GeneratePassword(20)
			if err != nil {
				result.Message = "生成强密码失败: " + err.Error()
				results[i] = result
				return
			}
			result.NewPassword = newPassword
			if dryRun {
				result.OK = true
				result.Message = "预览：未修改站点密码"
				results[i] = result
				return
			}
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				result.Message = "任务已取消"
				results[i] = result
				return
			}
			lock := m.siteLock(id)
			if !lock.TryLock() {
				result.Message = "该站点正在同步中，请稍后重试"
				results[i] = result
				return
			}
			defer lock.Unlock()
			oldPassword := m.decryptPassword(site)
			if oldPassword == "" {
				result.Message = "未保存密码，无法自动改密"
				results[i] = result
				return
			}
			siteCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
			ok, msg := m.changeOnePassword(siteCtx, site, oldPassword, newPassword)
			cancel()
			result.OK = ok
			result.Message = msg
			results[i] = result
		}(i, id)
	}
	wg.Wait()
	return results, nil
}

func (m *Manager) changeOnePassword(ctx context.Context, site *model.Site, oldPassword, newPassword string) (bool, string) {
	adapter, err := m.buildAdapter(ctx, site, m.decryptSession(site))
	if err != nil {
		return false, err.Error()
	}
	overviewOK := false
	if _, err := adapter.FetchOverview(ctx); err == nil {
		overviewOK = true
	}
	if !overviewOK {
		adapter.Close()
		adapter, _, err = m.loginWithPassword(ctx, site, oldPassword)
		if err != nil {
			return false, "登录失败: " + err.Error()
		}
	}
	defer adapter.Close()
	if err := adapter.ChangePassword(ctx, oldPassword, newPassword); err != nil {
		// The request may have failed after the site already changed the password.
		// Verify by logging in with the new password before reporting failure.
		if fresh, _, verifyErr := m.loginWithPassword(ctx, site, newPassword); verifyErr == nil {
			fresh.Close()
			if saveErr := m.saveNewPassword(ctx, site, newPassword); saveErr != nil {
				return true, "密码已修改，但写入本地库失败，请立即保存新密码: " + saveErr.Error()
			}
			_, msg := m.reauthenticateAfterPasswordChange(ctx, site, newPassword)
			return true, "密码已修改（站点响应异常，但新密码验证成功）。" + msg
		}
		return false, cleanPasswordError(err)
	}
	if saveErr := m.saveNewPassword(ctx, site, newPassword); saveErr != nil {
		return true, "密码已修改，但写入本地库失败，请立即保存新密码: " + saveErr.Error()
	}
	return m.reauthenticateAfterPasswordChange(ctx, site, newPassword)
}

// dropStoredSession wipes the locally cached credentials so nothing can keep
// using a session that was issued before the password change.
func (m *Manager) dropStoredSession(ctx context.Context, site *model.Site) {
	site.SessionEnc = nil
	site.AccessToken = nil
	site.TokenType = ""
	_ = m.store.SaveSession(ctx, site.ID, nil, "")
}

// reauthenticateAfterPasswordChange forces a clean re-login after a password
// change.
//
// A changed password invalidates every credential in principle, but most sites
// (new-api included) leave already issued session tokens alive. Reusing the
// cached session would therefore keep RelayHub in a stale "logged in" state:
// the account still looks authenticated even though the password no longer
// matches. Dropping the session first guarantees the next login starts from
// zero and proves the new password actually works.
func (m *Manager) reauthenticateAfterPasswordChange(ctx context.Context, site *model.Site, newPassword string) (bool, string) {
	m.dropStoredSession(ctx, site)
	fresh, _, err := m.loginWithPassword(ctx, site, newPassword)
	if err != nil {
		msg := "密码已修改并保存，旧登录已作废，但新密码重新登录失败，请手动重新登录: " + err.Error()
		_ = m.store.UpdateSiteSyncState(ctx, site.ID, "error", msg,
			site.CheckinEnabled, site.CheckedInToday, site.LastCheckinDay)
		site.Status = "error"
		site.LastError = msg
		return true, msg
	}
	fresh.Close()
	return true, "密码已修改，旧登录已失效，已用新密码重新登录"
}

func (m *Manager) saveNewPassword(ctx context.Context, site *model.Site, newPassword string) error {
	enc, err := m.keyring.EncryptBytes([]byte(newPassword))
	if err != nil {
		return err
	}
	if err := m.store.UpdateSitePassword(ctx, site.ID, enc); err != nil {
		return err
	}
	site.PasswordEnc = enc
	return nil
}

func cleanPasswordError(err error) string {
	msg := err.Error()
	lower := strings.ToLower(msg)
	if strings.Contains(lower, "verification") || strings.Contains(lower, "step-up") || strings.Contains(msg, "二次验证") {
		return "站点要求二次验证，无法自动改密，请在站点后台手动修改"
	}
	if strings.Contains(msg, "unauthorized") || strings.Contains(msg, "登录") {
		return "改密失败：登录状态无效"
	}
	return fmt.Sprintf("改密失败: %s", msg)
}
