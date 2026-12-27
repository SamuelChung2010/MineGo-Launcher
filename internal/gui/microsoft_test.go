package gui

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/SamuelChung2010/MineGo/core"
	"github.com/SamuelChung2010/MineGo/core/account"
	"github.com/SamuelChung2010/MineGo/core/event"
	"github.com/SamuelChung2010/MineGo/core/task"
	"github.com/SamuelChung2010/MineGo/internal/gui/fakecore"
	"github.com/egoist/mygo/ui"
)

func profileClick(t *testing.T, tt *ui.Tester, labels ...string) {
	t.Helper()
	for _, label := range labels {
		tt.Advance(2 * pageDuration)
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
	}
}

func hoverProfile(t *testing.T, tt *ui.Tester, label string) {
	t.Helper()
	tt.Advance(2 * pageDuration)
	if err := tt.Hover(label); err != nil {
		t.Fatal(err)
	}
	tt.Advance(2 * hoverDuration)
}

func TestMicrosoftGateAndDeviceDialog(t *testing.T) {
	fc, m, tt := newWiredTestHarness(t, fakecore.Options{InitialAccounts: []account.Account{}})
	tt.Resize(780, 520)
	tt.Advance(pageDuration)
	a, ok := tt.AccessByRole(ui.RoleRadio, "离线")
	if !ok || !a.Disabled || !tt.HasText(ownershipHint) || !launchDisabled(t, tt) {
		t.Fatalf("gate: %+v %v", a, tt.Texts())
	}
	for _, cancel := range []bool{true, false} {
		if err := tt.Click("微软登录"); err != nil {
			t.Fatal(err)
		}
		waitUntil(t, tt, "device code", func() bool { return tt.HasText("TEST-ONLY") })
		tt.Advance(pageDuration * 2)
		if err := tt.Click("复制代码"); err != nil || tt.Clipboard() != "TEST-ONLY" {
			t.Fatalf("copy: %v", err)
		}
		if cancel {
			if err := tt.Click("取消"); err != nil {
				t.Fatal(err)
			}
			waitUntil(t, tt, "cancel", func() bool { return m.loginTask == "" && !m.loginOpen.Peek() })
			tt.Advance(pageDuration * 2)
		} else {
			fc.StepAll()
			waitUntil(t, tt, "registration error", func() bool { return tt.HasText(account.ErrAppNotAuthorized.Error()) })
		}
	}
	assertCleanTester(t, tt)
}

func TestMicrosoftRemoveLastProfile(t *testing.T) {
	_, m, tt := newWiredTestHarness(t, fakecore.Options{})
	if err := tt.Click("正版"); err != nil {
		t.Fatal(err)
	}
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "账户详情", "移除账户")
	if len(m.profiles.Peek()) != 1 || m.removing.Peek() || !tt.HasText("确认移除") {
		t.Fatal("account removal skipped confirmation")
	}
	profileClick(t, tt, "取消", "移除账户", "确认移除")
	waitUntil(t, tt, "remove", func() bool { return len(m.profiles.Peek()) == 0 })
	if !tt.HasText(ownershipHint) {
		t.Fatal("gate not restored")
	}
	assertCleanTester(t, tt)
}

func TestOfflineOwnerLockedWithAnotherProfile(t *testing.T) {
	_, _, tt := newWiredTestHarness(t, fakecore.Options{InitialAccounts: []account.Account{
		{Kind: account.Microsoft, ID: "msa:b", Name: "Other", Verified: true},
		{Kind: account.Offline, ID: "offline:" + account.OfflineUUID("Steve"), Name: "Steve", Owner: "msa:a", OwnerName: "Alex"},
	}})
	if !launchDisabled(t, tt) || !tt.HasText("需重新登录 Alex 的微软账户") {
		t.Fatalf("locked profile: %v", tt.Texts())
	}
	hoverProfile(t, tt, "默认皮肤头像")
	profileClick(t, tt, "切换账号")
	if b, ok := tt.AccessByRole(ui.RoleButton, "移除当前离线名"); !ok || !b.Disabled {
		t.Fatal("locked name can be removed")
	}
	if _, ok := tt.Find("绑定"); ok {
		t.Fatal("locked profile can be rebound")
	}
	assertCleanTester(t, tt)
}

func TestOfflineOwnerSelection(t *testing.T) {
	_, _, tt := newWiredTestHarness(t, fakecore.Options{InitialAccounts: []account.Account{
		{Kind: account.Microsoft, ID: "msa:a", Name: "Alex", Verified: true},
		{Kind: account.Microsoft, ID: "msa:b", Name: "Other", Verified: true},
	}})
	if !launchDisabled(t, tt) || !tt.HasText("请选择要绑定的微软账户") {
		t.Fatalf("missing owner gate: %v", tt.Texts())
	}
	tt.Resize(780, 520)
	tt.Advance(pageDuration * 2)
	avatar, _ := tt.Find("默认皮肤头像")
	selector, ok := tt.Find("所属微软账户")
	if !ok || selector.Y <= avatar.Y+avatar.H || tt.HasExactText("绑定") {
		t.Fatal("unexpected binding row")
	}
	reason, ok := tt.Find("请选择要绑定的微软账户")
	play, _ := tt.Find("启动游戏")
	if !ok || reason.Y < selector.Y+selector.H || reason.Y+reason.H > play.Y {
		t.Fatalf("owner reason outside gap: %+v %+v %+v", selector, reason, play)
	}
	profileClick(t, tt, "所属微软账户", "Other")
	if launchDisabled(t, tt) {
		t.Fatal("selected verified owner did not enable launch")
	}
	clearAndType(t, tt, "离线玩家名", "Player2")
	if !launchDisabled(t, tt) {
		t.Fatal("owner choice leaked to another name")
	}
	profileClick(t, tt, "所属微软账户", "Other", "启动游戏")
	waitUntil(t, tt, "verified owner", func() bool { return tt.HasText("所属微软账户：Other") && tt.HasText("启动中") })
	assertCleanTester(t, tt)
}

func TestLoginSelectsSavedProfile(t *testing.T) {
	const uuid = "01234567-89ab-cdef-0123-456789abcdef"
	_, m, tt := newWiredTestHarness(t, fakecore.Options{InitialAccounts: []account.Account{
		{Kind: account.Microsoft, ID: "msa:" + uuid, UUID: uuid, Name: "Alex", Verified: true},
		{Kind: account.Microsoft, ID: "msa:b", Name: "Other", Verified: true},
	}})
	tt.Resize(780, 520)
	tt.Advance(pageDuration)
	profileClick(t, tt, "正版")
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "切换账户")
	if selected, ok := tt.AccessByRole(ui.RoleMenuItemRadio, "Other"); !ok || !selected.Checked || !tt.HasText("✓") {
		t.Fatalf("missing current account: %+v", selected)
	}
	profileClick(t, tt, "Alex")
	if m.selectedProfile.Peek() != "msa:"+uuid {
		t.Fatal("switch failed")
	}
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "切换账户", "Other")
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "切换账户", "添加微软账户")
	waitUntil(t, tt, "device code", func() bool { return tt.HasText("TEST-ONLY") })
	id := string(m.loginTask)
	m.Apply([]event.Event{
		{Kind: core.MicrosoftSignedIn, TaskID: "old", Message: "msa:b"},
		{Kind: core.MicrosoftSignedIn, TaskID: id, Message: "msa:" + uuid},
		{Kind: event.TaskFinished, TaskID: id},
	})
	waitUntil(t, tt, "saved account", func() bool {
		return !m.loginOpen.Peek() && tt.HasText("Alex") && m.selectedProfile.Peek() == "msa:"+uuid
	})
	tt.Advance(pageDuration * 2)
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "账户详情", "复制 UUID")
	if !tt.HasText(uuid) || tt.Clipboard() != uuid {
		t.Fatal("missing Minecraft UUID")
	}
	assertCleanTester(t, tt)
}

func TestRemoveAndRebindOfflineName(t *testing.T) {
	_, m, tt := newWiredTestHarness(t, fakecore.Options{})
	tt.Resize(780, 520)
	tt.Advance(pageDuration)
	hoverProfile(t, tt, "默认皮肤头像")
	profileClick(t, tt, "切换账号", "移除当前离线名", "确认移除")
	waitUntil(t, tt, "unbound", func() bool {
		return len(m.offlineProfiles.Peek()) == 0 && tt.HasText("启动时将绑定到 Alex") && !launchDisabled(t, tt)
	})
	profileClick(t, tt, "启动游戏")
	waitUntil(t, tt, "rebound", func() bool { return tt.HasText("所属微软账户：Alex") && tt.HasText("启动中") })
	assertCleanTester(t, tt)
}

func TestMicrosoftLayout(t *testing.T) {
	_, _, tt := newWiredTestHarness(t, fakecore.Options{})
	tt.Resize(780, 520)
	tt.Advance(2 * pageDuration)
	offline, _ := tt.Find("默认皮肤头像")
	profileClick(t, tt, "正版")
	tt.Advance(2 * pageDuration)
	online, ok := tt.Find("微软账户头像")
	name, named := tt.Find("Alex")
	if !ok || !named || online != offline || name.Y <= online.Y+online.H || name.Center().X != online.Center().X {
		t.Fatalf("profile positions: %+v %+v %+v", offline, online, name)
	}
	for _, label := range []string{"微软登录", "查看 UUID", "移除账户", "切换微软账户", "皮肤"} {
		if _, ok := tt.Find(label); ok {
			t.Fatalf("unexpected %s", label)
		}
	}
	for _, role := range []ui.AccessRole{ui.RoleButton, ui.RoleTextField} {
		if _, ok := tt.AccessByRole(role, "Alex"); ok {
			t.Fatal("name must be plain text")
		}
	}
	check := func(want bool) {
		t.Helper()
		for _, label := range []string{"皮肤与披风", "账户详情", "切换账户"} {
			if _, ok := tt.Find(label); ok != want {
				t.Fatalf("tool %s visible=%v", label, ok)
			}
		}
	}
	check(false)
	hoverProfile(t, tt, "Alex")
	check(true)
	hoverProfile(t, tt, "启动游戏")
	check(false)
	assertCleanTester(t, tt)
}

func TestExpiredMicrosoftProfile(t *testing.T) {
	_, m, tt := newWiredTestHarness(t, fakecore.Options{InitialAccounts: []account.Account{
		{Kind: account.Microsoft, ID: "msa:a", Name: "Alex"},
	}})
	if !tt.HasExactText("登录已失效") || tt.HasExactText("微软登录") || !launchDisabled(t, tt) {
		t.Fatalf("expired login: %v", tt.Texts())
	}
	hoverProfile(t, tt, "微软账户头像")
	profileClick(t, tt, "皮肤与披风")
	for _, item := range skinMenuItems {
		if a, ok := tt.AccessByRole(ui.RoleMenuItem, item); !ok || !a.Disabled {
			t.Errorf("expired %s: %+v", item, a)
		}
	}
	tt.Key(0, ui.KeyEscape)
	profileClick(t, tt, "重新登录")
	waitUntil(t, tt, "re-login", func() bool { return tt.HasText("TEST-ONLY") })
	profileClick(t, tt, "取消")
	// Even an offline view restored with stale state cannot start.
	m.accountMode.Set(1)
	tt.Frame()
	if !launchDisabled(t, tt) || !tt.HasText("请登录拥有 Java 版的微软账户") {
		t.Fatal(tt.Texts())
	}
	assertCleanTester(t, tt)
}

type bindingAPI struct {
	core.API
	started                    chan [2]string
	release                    chan struct{}
	fail, skipWrite            bool
	bound, launched, premature atomic.Bool
}

func (b *bindingAPI) BindOffline(ctx context.Context, name, owner string) error {
	b.started <- [2]string{name, owner}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-b.release:
	}
	if b.fail {
		return errors.New("模拟绑定失败")
	}
	if b.skipWrite {
		return nil
	}
	err := b.API.BindOffline(ctx, name, owner)
	b.bound.Store(err == nil)
	return err
}

func (b *bindingAPI) Launch(id string) task.ID {
	b.premature.Store(!b.bound.Load())
	b.launched.Store(true)
	return b.API.Launch(id)
}

func TestLaunchBindsOfflineFirst(t *testing.T) {
	for _, scope := range []string{"success", "failure", "changed name", "missing verification"} {
		t.Run(scope, func(t *testing.T) {
			fc := fakecore.New(fakecore.Options{ManualStep: true, InitialAccounts: []account.Account{
				{Kind: account.Microsoft, ID: "msa:a", Name: "Alex", Verified: true},
				{Kind: account.Microsoft, ID: "msa:b", Name: "Expired"},
			}})
			defer fc.Close()
			b := &bindingAPI{API: fc, started: make(chan [2]string, 2), release: make(chan struct{}), fail: scope == "failure", skipWrite: scope == "missing verification"}
			m := NewModel(b)
			m.LoadSync(t.Context())
			tt := ui.NewTester(m.View, 780, 520)
			defer tt.Close()
			if !tt.HasText("启动时将绑定到 Alex") || launchDisabled(t, tt) {
				t.Fatal(tt.Texts())
			}
			profileClick(t, tt, "启动游戏")
			waitUntil(t, tt, "bind", func() bool { return len(b.started) > 0 })
			if got := <-b.started; got != [2]string{"Steve", "msa:a"} || !launchDisabled(t, tt) || b.launched.Load() {
				t.Fatalf("binding %v", got)
			}
			if scope == "changed name" {
				clearAndType(t, tt, "离线玩家名", "NewPlayer")
			}
			close(b.release)
			waitUntil(t, tt, "bind result", func() bool { return !m.binding.Peek() })
			switch scope {
			case "success":
				waitUntil(t, tt, "launch", func() bool { return m.lastLaunchTaskID.Peek() != "" })
				if !b.launched.Load() || b.premature.Load() || !tt.HasText("所属微软账户：Alex") {
					t.Fatal("launch ordering")
				}
			case "failure":
				if b.launched.Load() || !tt.HasText("绑定失败：模拟绑定失败") || launchDisabled(t, tt) {
					t.Fatal(tt.Texts())
				}
			case "missing verification":
				if b.launched.Load() || !tt.HasText(account.ErrOwnershipRequired.Error()) {
					t.Fatal("launched without a verified binding")
				}
			case "changed name":
				if b.launched.Load() || !tt.HasText("账户或版本已变化") {
					t.Fatal(tt.Texts())
				}
			}
			assertCleanTester(t, tt)
		})
	}
}

func TestLinuxCredentialHint(t *testing.T) {
	message := account.ErrCredentials.Error()
	got := accountLoginError(message, true)
	for _, want := range []string{"密钥环", "libsecret", "Secret Service", "不会将令牌保存为明文"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	if accountLoginError(message, false) != message || accountLoginError("网络错误", true) != "网络错误" {
		t.Fatal("changed unrelated or non-Linux login error")
	}
}
