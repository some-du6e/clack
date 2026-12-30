package core

import (
	"bytes"
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/some-du6e/clack/internal/slack"
)

// Preferences-dialog writes beyond SetPref, each the call Slack's web
// client makes (gantry-v2 prefs dialog, 2026-11).

// SetMultiplePrefs writes several account prefs in one users.prefs.set
// (prefs={"name":value,…}), like Slack's setMultipleUserPrefsByApi (Mark
// as read sets mark_msgs_read_immediately and start_scroll_at_oldest
// together). Values keep their JSON type; the local copy is updated and a
// "prefs" event fires.
func (a *App) SetMultiplePrefs(ctx context.Context, kv map[string]any) error {
	b, err := json.Marshal(kv)
	if err != nil {
		return err
	}
	if err := a.C.Call(ctx, "users.prefs.set", url.Values{"prefs": {string(b)}}, nil); err != nil {
		return err
	}
	set := make(map[string]json.RawMessage, len(kv))
	for k, v := range kv {
		j, _ := json.Marshal(v)
		set[k] = j
	}
	a.mergePrefs(set)
	p := a.Prefs()
	a.emit(Event{Type: "prefs", Prefs: &p})
	return nil
}

type globalNotifyCache struct {
	raw    []byte
	global map[string]json.RawMessage
}

// GlobalNotifyPref is one of the global notification prefs Slack keeps in
// users.prefs all_notifications_prefs.global (global_desktop,
// global_keywords, threads_everything, no_text_in_notifications,
// push_idle_wait, …).
func (a *App) GlobalNotifyPref(name string) (json.RawMessage, bool) {
	raw, ok := a.Pref("all_notifications_prefs")
	if !ok || len(raw) == 0 {
		return nil, false
	}
	if c := a.globalNotify.Load(); c != nil && bytes.Equal(c.raw, raw) {
		v, ok := c.global[name]
		return v, ok
	}
	var n struct {
		Global map[string]json.RawMessage `json:"global"`
	}
	if s := parsePrefString(raw); s != "" {
		_ = json.Unmarshal([]byte(s), &n)
	}
	rawCopy := append([]byte(nil), raw...)
	a.globalNotify.Store(&globalNotifyCache{raw: rawCopy, global: n.Global})
	v, ok := n.Global[name]
	return v, ok
}

// GlobalNotifyBool is GlobalNotifyPref as a boolean (def when absent).
func (a *App) GlobalNotifyBool(name string, def bool) bool {
	v, ok := a.GlobalNotifyPref(name)
	if !ok {
		return def
	}
	return prefTruthy(v, def)
}

// GlobalNotifyString is GlobalNotifyPref as text (numbers as digits).
func (a *App) GlobalNotifyString(name string) string {
	v, _ := a.GlobalNotifyPref(name)
	var s string
	if json.Unmarshal(v, &s) == nil {
		return s
	}
	var f float64
	if json.Unmarshal(v, &f) == nil {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return ""
}

// SetGlobalNotifyPref writes a global notification pref the way Slack's
// setNotificationsGlobalPref does: users.prefs.setNotifications with
// name, value (as text), global=true, sync=false. Prefs are re-read so
// all_notifications_prefs shows the change, and a "prefs" event fires.
func (a *App) SetGlobalNotifyPref(ctx context.Context, name string, value any) error {
	v := notifyValue(value)
	err := a.C.Call(ctx, "users.prefs.setNotifications", url.Values{"name": {name}, "value": {v},
		"global": {"true"}, "sync": {"false"}}, nil)
	if err != nil {
		return err
	}
	if _, err := a.RefreshPrefs(ctx); err == nil {
		p := a.Prefs()
		a.emit(Event{Type: "prefs", Prefs: &p})
	}
	return nil
}

// VIPs is the VIP list, users.prefs vip_users (comma-separated user ids).
func (a *App) VIPs() []string {
	var out []string
	for _, id := range strings.Split(a.PrefString("vip_users"), ",") {
		if id = strings.TrimSpace(id); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// RemoveVIP takes user off the VIP list (users.priority.remove, like
// Slack's "Add/remove user from priority status"); vip_users is updated
// locally (Slack's vip_users_updated follows) and a "prefs" event fires.
func (a *App) RemoveVIP(ctx context.Context, user string) error {
	if err := a.C.Call(ctx, "users.priority.remove", url.Values{"user": {user}}, nil); err != nil {
		return err
	}
	var keep []string
	for _, id := range a.VIPs() {
		if id != user {
			keep = append(keep, id)
		}
	}
	a.setRawPref("vip_users", strings.Join(keep, ","))
	return nil
}

// AddVIP puts user on the VIP list (users.priority.add).
func (a *App) AddVIP(ctx context.Context, user string) error {
	if err := a.C.Call(ctx, "users.priority.add", url.Values{"user": {user}, "reason": {"add-user-to-priority"}}, nil); err != nil {
		return err
	}
	ids := a.VIPs()
	for _, id := range ids {
		if id == user {
			return nil
		}
	}
	a.setRawPref("vip_users", strings.Join(append(ids, user), ","))
	return nil
}

// setRawPref updates one pref locally (after a write that isn't
// users.prefs.set) and emits "prefs".
func (a *App) setRawPref(name string, value any) {
	j, _ := json.Marshal(value)
	a.mergePrefs(map[string]json.RawMessage{name: j})
	p := a.Prefs()
	a.emit(Event{Type: "prefs", Prefs: &p})
}

// SetGlobalNotifyPrefs writes several global notification prefs in one
// users.prefs.setNotifications (prefs=[{name,value}], global=true), like
// Slack's setNotificationsMultiGlobalPrefsByApi ("What to notify you
// about" sets global_desktop and global_mobile together).
func (a *App) SetGlobalNotifyPrefs(ctx context.Context, kv map[string]any) error {
	type nv struct {
		Name  string `json:"name"`
		Value string `json:"value"`
	}
	var list []nv
	for k, v := range kv {
		list = append(list, nv{k, notifyValue(v)})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })
	b, _ := json.Marshal(list)
	if err := a.C.Call(ctx, "users.prefs.setNotifications", url.Values{"prefs": {string(b)}, "global": {"true"}}, nil); err != nil {
		return err
	}
	if _, err := a.RefreshPrefs(ctx); err == nil {
		p := a.Prefs()
		a.emit(Event{Type: "prefs", Prefs: &p})
	}
	return nil
}

// notifyValue is a notification pref's value as setNotifications takes it.
func notifyValue(value any) string {
	switch x := value.(type) {
	case string:
		return x
	case bool:
		return strconv.FormatBool(x)
	case int:
		return strconv.Itoa(x)
	}
	b, _ := json.Marshal(value)
	return string(b)
}

// TeamURL is the workspace's web address (https://<domain>.slack.com/),
// "" before the first users.prefs/team load.
func (a *App) TeamURL() string {
	a.S.RLock()
	d := a.S.TeamDomain
	a.S.RUnlock()
	if d == "" {
		return ""
	}
	return "https://" + d + ".slack.com/"
}

// WorkflowAppAuth is one app in Preferences > Connected accounts > "Apps
// connected through workflows" (apps.auth.external.userAuths.get apps):
// the workflowAppsAuth store's entry (boot-shared uxbL, selectors lsX5).
type WorkflowAppAuth struct {
	AppID, Name, Icon string
	// Providers are the app's providers in the response's order (lsX5.iN,
	// which ConnectedWorkflowAccountManageModal walks with Object.entries).
	Providers []WorkflowProvider
}

// WorkflowProvider is one provider of an app's auths.
type WorkflowProvider struct {
	Key, Name string // provider key, provider_name
	Tokens    []WorkflowToken
}

// WorkflowToken is one of a provider's valid_tokens.
type WorkflowToken struct {
	ID             string // external_token_id
	ExternalUserID string // external_user_id, the account the modal names
	AuthModel      string // user_oauth, dwa_user, dwa_app (vendors BRj2)
}

// DWA reports a domain-wide auth (KYUQ isDwaAuthModel: dwa_user or
// dwa_app), which the manage modal lists as "Added by your
// administrator", without Disconnect.
func (t WorkflowToken) DWA() bool { return t.AuthModel == "dwa_user" || t.AuthModel == "dwa_app" }

// WorkflowAppAuths is Slack's fetchUserAuth (reason fetch_user_auth):
// the third-party accounts the viewer set up through workflows, by app.
func (a *App) WorkflowAppAuths(ctx context.Context) ([]WorkflowAppAuth, error) {
	var r struct {
		Apps map[string]struct {
			AppName    string          `json:"app_name"`
			AppIconURL string          `json:"app_icon_url"`
			Providers  json.RawMessage `json:"providers"`
		} `json:"apps"`
	}
	if err := a.C.Call(ctx, "apps.auth.external.userAuths.get", url.Values{"reason": {"fetch_user_auth"}}, &r); err != nil {
		return nil, err
	}
	out := make([]WorkflowAppAuth, 0, len(r.Apps))
	for id, ap := range r.Apps {
		out = append(out, WorkflowAppAuth{AppID: id, Name: ap.AppName, Icon: ap.AppIconURL, Providers: workflowProviders(ap.Providers)})
	}
	slices.SortFunc(out, func(x, y WorkflowAppAuth) int {
		return strings.Compare(strings.ToLower(x.Name), strings.ToLower(y.Name))
	})
	return out, nil
}

// workflowProviders decodes an app's providers object, keeping its keys'
// order.
func workflowProviders(raw json.RawMessage) []WorkflowProvider {
	var out []WorkflowProvider
	_ = jsonObjectEach(raw, func(key string, v json.RawMessage) {
		var p struct {
			ProviderName string `json:"provider_name"`
			ValidTokens  []struct {
				ExternalTokenID string `json:"external_token_id"`
				ExternalUserID  string `json:"external_user_id"`
				AuthModel       string `json:"auth_model"`
			} `json:"valid_tokens"`
		}
		if json.Unmarshal(v, &p) != nil {
			return
		}
		wp := WorkflowProvider{Key: key, Name: p.ProviderName}
		for _, t := range p.ValidTokens {
			wp.Tokens = append(wp.Tokens, WorkflowToken{ID: t.ExternalTokenID, ExternalUserID: t.ExternalUserID, AuthModel: t.AuthModel})
		}
		out = append(out, wp)
	})
	return out
}

// jsonObjectEach calls f for each member of a JSON object, in order.
func jsonObjectEach(raw json.RawMessage, f func(key string, v json.RawMessage)) error {
	if len(raw) == 0 {
		return nil
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') {
		return nil
	}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k, _ := t.(string)
		var v json.RawMessage
		if err := d.Decode(&v); err != nil {
			return err
		}
		f(k, v)
	}
	return nil
}

// DeleteUserAuth is Slack's deleteUserAuth (boot-shared F/EF):
// apps.auth.external.delete (external_token_id, reason delete-user-auth),
// after which the caller fetches the auths again (fetchUserAuth).
func (a *App) DeleteUserAuth(ctx context.Context, externalTokenID string) error {
	return a.C.Call(slack.NoBackoff(ctx), "apps.auth.external.delete", url.Values{ // a click: a retry after a failure is deliberate
		"external_token_id": {externalTokenID},
		"reason":            {"delete-user-auth"},
	}, nil)
}

// RequestEmailCode is useEmailVerificationHandlers' code request
// (boot-shared 3+f0, fetcher vendors knqT): signup.confirmEmail for the
// viewer's email in the client's locale, which emails a 6-character code.
func (a *App) RequestEmailCode(ctx context.Context, email, locale string) error {
	v := url.Values{
		"locale":      {locale},
		"reason":      {"request-new-email-verification-code"},
		"entry_point": {"use-email-verification-handlers"},
	}
	if email != "" { // ...t ? {email: t} : {}
		v.Set("email", email)
	}
	return a.C.Call(slack.NoBackoff(ctx), "signup.confirmEmail", v, nil) // "Request a new code" repeats it on purpose
}

// ConfirmEmailCode is VerifyEmailModal's code check (3+f0, fetcher
// vendors wIr1): signin.confirmCode with the email and the typed code.
func (a *App) ConfirmEmailCode(ctx context.Context, email, code string) error {
	v := url.Values{
		"code":   {code},
		"reason": {"verify email modal code confirmation"},
	}
	if email != "" {
		v.Set("email", email)
	}
	return a.C.Call(slack.NoBackoff(ctx), "signin.confirmCode", v, nil)
}

// EmailVerified is users.emailVerificationStatus.get is_verified (Privacy
// & visibility lists blocked invitations only for a verified email).
func (a *App) EmailVerified(ctx context.Context) (bool, error) {
	var r struct {
		IsVerified bool `json:"is_verified"`
	}
	err := a.C.Call(ctx, "users.emailVerificationStatus.get", url.Values{"reason": {"privacy-visibility/use-email-verification-status"}}, &r)
	return r.IsVerified, err
}

// BlockedInviteEmails is users.listIgnoredUsers emails: the people whose
// Slack Connect invitations the viewer blocked.
func (a *App) BlockedInviteEmails(ctx context.Context) ([]string, error) {
	var r struct {
		Emails []string `json:"emails"`
	}
	err := a.C.Call(ctx, "users.listIgnoredUsers", url.Values{"reason": {"privacy-visibility/use-blocked-emails-list"}}, &r)
	return r.Emails, err
}

// UnblockInvites is users.removeUserBlock: invitations from email arrive
// again.
func (a *App) UnblockInvites(ctx context.Context, email string) error {
	return a.C.Call(ctx, "users.removeUserBlock", url.Values{"email": {email}, "reason": {"privacy-visibility/remove-user-block"}}, nil)
}

// HiddenUsers is users.prefs hidden_users (People you've hidden).
func (a *App) HiddenUsers() []string { return SearchExcludedChannels(a.PrefString("hidden_users")) }
