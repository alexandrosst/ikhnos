package kernel

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"ikhnos/internal/link"
	"ikhnos/internal/measure"
	"ikhnos/internal/store"
)

// Settings are the knobs an administrator can turn without redeploying anything. They are stored
// per organization; anything missing or out of range falls back to a default.
type Settings struct {
	// SnapshotMinutes is how often the topology is recorded (it is also recorded right after a change).
	SnapshotMinutes int `json:"snapshotMinutes"`
	// RetentionDays is how long history is kept, thinned as it ages; MaxHistoryMB caps its size.
	RetentionDays int `json:"retentionDays"`
	MaxHistoryMB  int `json:"maxHistoryMb"`
	// TombstoneRetentionDays is how long a record that disappeared from an agent's report is still shown as gone
	// before it is removed for good.
	TombstoneRetentionDays int `json:"tombstoneRetentionDays"`
	// EventRetentionDays is how long the event/drift log is kept before old entries are pruned. Zero (the default)
	// means events are kept forever; this never touches the audit trail, which is never pruned here.
	EventRetentionDays int `json:"eventRetentionDays"`
	// ConsistencyMinutes is how often each agent re-sends its full picture so the server can check its own.
	ConsistencyMinutes int `json:"consistencyMinutes"`
	// StaleAfterBeats is how many missed heartbeats make an agent's records stale.
	StaleAfterBeats int `json:"staleAfterBeats"`
	// FlowStaleSeconds is how long an observed link may go unseen before it is shown as quiet. Stored in
	// seconds (not hours) so an administrator who wants near-real-time feedback after a deliberate change
	// (a migration, a decommission) can set it in seconds or minutes instead of waiting out a coarser unit;
	// the UI offers a unit picker over this same underlying value.
	FlowStaleSeconds int `json:"flowStaleSeconds"`
	// MeasureSeconds is how often agents that allow it time the path to the addresses they talk to.
	MeasureSeconds int `json:"measureSeconds"`
	// MeasureObserved lets the server also have agents time the outside addresses their clusters call most, which it works out from the
	// traffic (only at access level 2 and above, and only where the agent allows measuring). Off, the default: only the addresses an
	// administrator asked for (ProbeTargets) and the ones being tested are measured.
	MeasureObserved bool `json:"measureObserved"`
	// ProbeTargets are addresses an administrator asked a cluster to measure, and, when MeasureObserved is on, the ones its traffic shows.
	ProbeTargets []ProbeTarget `json:"probeTargets"`
	// Links are the pairs of clusters whose link an administrator asked to watch. Only listed pairs are measured, in both
	// directions; see LinkSetting.
	Links []LinkSetting `json:"links"`
	// DeciderURL, when set, is an HTTP endpoint that also gets to recommend placements (see docs).
	DeciderURL        string `json:"deciderUrl"`
	DeciderName       string `json:"deciderName"`
	DeciderTimeoutSec int    `json:"deciderTimeoutSec"`
	// DeciderSecret, when set, signs every request this server sends to DeciderURL (HMAC-SHA256 over the request
	// timestamp and body; see decideSign.go), so the decider can tell a call from this server apart from anyone
	// who guesses or intercepts its address. Unlike DeciderURL it is never sent back to a client once saved, even
	// to an administrator: the API only ever says whether one is set (SettingsDoc.DeciderSecretSet), the same way
	// a password or API key field would. See putSettings for how a client sets, keeps or clears it.
	DeciderSecret string `json:"deciderSecret,omitempty"`
	// ImageRegistry, ImageTag and ImageDigest say where the agent image (and the chart) come from in this
	// organisation's install commands. They are per organisation on purpose: any account can create an organisation,
	// so a server-wide value editable by "an administrator" would let a stranger redirect everyone's installs; here
	// each organisation only decides what its own clusters pull. Empty means "use the server's --image-* flags", and
	// if those are empty too, the chart's own defaults. See ImageConfig for the rules.
	ImageRegistry string `json:"imageRegistry"`
	ImageTag      string `json:"imageTag"`
	ImageDigest   string `json:"imageDigest"`
	// ServerClusterID is the cluster (an agent's cluster id) this server, and so FUSION's gateway, runs in, when a person
	// chose it. Empty: the install told the server (IKHNOS_CLUSTER_ID), or it is worked out from what agents report.
	ServerClusterID string `json:"serverClusterId,omitempty"`
}

// ProbeTarget is a place an administrator wants measured from one cluster.
type ProbeTarget struct {
	ID        string `json:"id"`
	ClusterID string `json:"clusterId"`
	Label     string `json:"label"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
}

func DefaultSettings() Settings {
	return Settings{SnapshotMinutes: 5, RetentionDays: 30, MaxHistoryMB: 512, ConsistencyMinutes: 15, StaleAfterBeats: 4, MeasureSeconds: 120, ProbeTargets: []ProbeTarget{}, Links: []LinkSetting{}, DeciderTimeoutSec: 10, TombstoneRetentionDays: 7, EventRetentionDays: 0, FlowStaleSeconds: 300}
}

func inRange(name string, v *int, lo, hi int) error {
	if *v < lo || *v > hi {
		return fmt.Errorf("%s must be between %d and %d", name, lo, hi)
	}
	return nil
}

// Normalize checks a settings document and fills defaults for anything left at zero, applying the default
// decider policy (public addresses only).
func (s Settings) Normalize() (Settings, error) { return s.NormalizeFor(context.Background(), nil) }

// NormalizeFor is Normalize under an operator's decider policy (see DeciderPolicy; nil is the default).
func (s Settings) NormalizeFor(ctx context.Context, dp *DeciderPolicy) (Settings, error) {
	d := DefaultSettings()
	pick := func(v *int, def int) {
		if *v == 0 {
			*v = def
		}
	}
	pick(&s.SnapshotMinutes, d.SnapshotMinutes)
	pick(&s.RetentionDays, d.RetentionDays)
	pick(&s.MaxHistoryMB, d.MaxHistoryMB)
	pick(&s.ConsistencyMinutes, d.ConsistencyMinutes)
	pick(&s.StaleAfterBeats, d.StaleAfterBeats)
	pick(&s.FlowStaleSeconds, d.FlowStaleSeconds)
	pick(&s.MeasureSeconds, d.MeasureSeconds)
	pick(&s.DeciderTimeoutSec, d.DeciderTimeoutSec)
	pick(&s.TombstoneRetentionDays, d.TombstoneRetentionDays)
	// EventRetentionDays is not picked: zero is its own default (keep forever), not a placeholder for one.
	for _, c := range []struct {
		n      string
		v      *int
		lo, hi int
	}{
		{"the snapshot interval (minutes)", &s.SnapshotMinutes, 1, 1440},
		{"history retention (days)", &s.RetentionDays, 1, 365},
		{"the history size limit (MB)", &s.MaxHistoryMB, 16, 8192},
		{"the consistency check interval (minutes)", &s.ConsistencyMinutes, 1, 240},
		{"the number of missed heartbeats", &s.StaleAfterBeats, 2, 20},
		{"the quiet-link time (seconds)", &s.FlowStaleSeconds, 1, 30 * 24 * 3600},
		{"the measurement interval (seconds)", &s.MeasureSeconds, int(measure.MinInterval / time.Second), 3600},
		{"the decider timeout (seconds)", &s.DeciderTimeoutSec, 1, 25},
		{"tombstone retention (days)", &s.TombstoneRetentionDays, 1, 90},
	} {
		if err := inRange(c.n, c.v, c.lo, c.hi); err != nil {
			return s, err
		}
	}
	// EventRetentionDays is opt-in: 0 keeps events forever; any other value must be a sane range.
	if s.EventRetentionDays != 0 {
		if err := inRange("event retention (days)", &s.EventRetentionDays, 7, 3650); err != nil {
			return s, err
		}
	}
	if len(s.ProbeTargets) > 50 {
		return s, fmt.Errorf("at most 50 measurement targets")
	}
	seen := map[string]bool{}
	out := make([]ProbeTarget, 0, len(s.ProbeTargets))
	for _, t := range s.ProbeTargets {
		t.Host, t.Label = strings.TrimSpace(t.Host), strings.TrimSpace(t.Label)
		if t.ClusterID == "" {
			return s, fmt.Errorf("choose which cluster measures %q", t.Host)
		}
		if err := measure.CheckTarget(t.Host, t.Port); err != nil {
			return s, fmt.Errorf("measurement target %q: %v", t.Host, err)
		}
		if len(t.Label) > 80 {
			return s, fmt.Errorf("a measurement label is at most 80 characters")
		}
		if t.ID == "" {
			t.ID = "pt-" + NewTokenID()
		}
		if seen[t.ID] {
			return s, fmt.Errorf("duplicate measurement target id")
		}
		seen[t.ID] = true
		out = append(out, t)
	}
	s.ProbeTargets = out
	links, err := NormalizeLinks(s.Links)
	if err != nil {
		return s, err
	}
	s.Links = links
	s.DeciderName = strings.TrimSpace(s.DeciderName)
	if len(s.DeciderName) > 60 {
		return s, fmt.Errorf("the decider's name is at most 60 characters")
	}
	if n := len(s.DeciderSecret); n > 0 && (n < 16 || n > 200) {
		return s, fmt.Errorf("the decider secret must be between 16 and 200 characters")
	}
	img, err := ImageConfig{s.ImageRegistry, s.ImageTag, s.ImageDigest}.Normalize()
	if err != nil {
		return s, err
	}
	s.ImageRegistry, s.ImageTag, s.ImageDigest = img.Registry, img.Tag, img.Digest
	if s.ServerClusterID = strings.TrimSpace(s.ServerClusterID); s.ServerClusterID != "" && !clusterIDRe.MatchString(s.ServerClusterID) {
		return s, fmt.Errorf("the server's cluster is a cluster id like cl-0123456789")
	}
	if s.DeciderURL = strings.TrimSpace(s.DeciderURL); s.DeciderURL != "" {
		if len(s.DeciderURL) > 2048 {
			return s, fmt.Errorf("the decider address is at most 2048 characters")
		}
		if err := dp.CheckURL(ctx, s.DeciderURL); err != nil {
			return s, err
		}
	}
	return s, nil
}

type settingsHolder struct {
	mu  sync.RWMutex
	s   Settings
	rev int64 // how many times the settings were saved; see SettingsRev
	ok  bool
	// save serialises saves, so that checking a client's revision and storing its document are one step.
	save sync.Mutex
}

// StoredSettings is how the settings are kept: the document itself plus its revision, in the one row, so that the two
// can never disagree. An older server reads the row as plain settings (the extra key is ignored), and a row written
// by one has no revision, which reads as 0.
type StoredSettings struct {
	Settings
	Rev int64 `json:"_rev,omitempty"`
}

// SettingsRev is the revision of the settings returned by Settings: 0 until they were first saved, then up by one with every
// save. A client that edits the document sends the revision it started from, and a save is refused if another one came in since.
func (c *Core) SettingsRev() int64 {
	c.settings.mu.RLock()
	defer c.settings.mu.RUnlock()
	return c.settings.rev
}

// SettingsAt returns the current settings together with their revision, read as one.
func (c *Core) SettingsAt() (Settings, int64) {
	c.settings.mu.RLock()
	defer c.settings.mu.RUnlock()
	if !c.settings.ok {
		return DefaultSettings(), c.settings.rev
	}
	return c.settings.s, c.settings.rev
}

// Settings returns the current settings (defaults until something was saved).
func (c *Core) Settings() Settings {
	c.settings.mu.RLock()
	defer c.settings.mu.RUnlock()
	if !c.settings.ok {
		return DefaultSettings()
	}
	return c.settings.s
}

// LoadSettings reads the stored settings at startup. Unreadable or invalid stored values fall back
// to the defaults rather than stopping the server.
func (c *Core) LoadSettings(ctx context.Context) {
	data, err := c.Store.GetSettings(ctx, c.OrgID)
	if err != nil || data == nil {
		return
	}
	var st StoredSettings
	if err := json.Unmarshal(data, &st); err != nil {
		c.Log.Warn("stored settings are unreadable; using defaults", "err", err)
		return
	}
	s := st.Settings
	// The decider secret is kept sealed. One that cannot be opened switches the decider off, never leaves it on without its signature:
	// requests that are no longer signed would be accepted by a decider that was set up to check them, and trusted by one that is not.
	stored := s.DeciderSecret
	if plain, err := c.Sealer.Open(SealDeciderSecret, c.OrgID, stored); err != nil {
		c.Log.Error("the stored decider secret cannot be opened, so the external decider is switched off; "+err.Error(), "org", c.OrgID)
		s.DeciderURL, s.DeciderSecret = "", ""
	} else {
		s.DeciderSecret = plain
	}
	// A decider saved by an earlier version (or under a wider allow-list) may no longer be permitted. Switch
	// only the decider off, loudly, and keep everything else; the dial-time check would refuse it anyway.
	if u := strings.TrimSpace(s.DeciderURL); u != "" {
		if err := c.Decider.CheckURL(ctx, u); err != nil {
			c.Log.Warn("the stored external decider is switched off: "+err.Error()+". To keep using it, list its address range in --decider-allow-cidrs and save the setting again", "org", c.OrgID)
			s.DeciderURL = ""
		}
	}
	// A pair that no longer passes the checks (an id saved before they existed) is dropped on its own, loudly: failing the whole
	// document here would put every other setting of the organisation back to its default.
	s.Links = c.usableStoredLinks(s.Links)
	n, err := s.NormalizeFor(ctx, c.Decider)
	if err != nil {
		c.Log.Warn("stored settings are invalid; using defaults", "err", err)
		return
	}
	c.settings.mu.Lock()
	c.settings.s, c.settings.rev, c.settings.ok = n, st.Rev, true
	c.settings.mu.Unlock()
	// Plain, or sealed under a key that is no longer the first: stored again under the first, as the same revision (nothing the person sees
	// changed).
	if !c.Sealer.Current(stored) && n.DeciderSecret != "" {
		if body, err := c.storedSettings(n, st.Rev); err != nil {
			c.Log.Error("the decider secret could not be sealed", "org", c.OrgID, "err", err)
		} else if err := c.Store.PutSettings(ctx, c.OrgID, body, c.Now()); err != nil {
			c.Log.Error("the decider secret could not be stored sealed", "org", c.OrgID, "err", err)
		}
	}
}

// SealDeciderSecret is what the decider secret of an organisation is bound to when it is sealed.
const SealDeciderSecret = "decider-secret"

// storedSettings is the document as it is written: the secret in it sealed (when the server has a key), the rest as it is.
func (c *Core) storedSettings(s Settings, rev int64) ([]byte, error) {
	sealed, err := c.Sealer.Seal(SealDeciderSecret, c.OrgID, s.DeciderSecret)
	if err != nil {
		return nil, err
	}
	s.DeciderSecret = sealed
	return json.Marshal(StoredSettings{Settings: s, Rev: rev})
}

// SaveSettings validates, stores and applies new settings, and records who changed what. It replaces the document
// whatever happened to it since the caller read it; SaveSettingsAt is the version that notices.
func (c *Core) SaveSettings(ctx context.Context, actor string, s Settings) (Settings, error) {
	n, _, err := c.SaveSettingsAt(ctx, actor, nil, s)
	return n, err
}

// SaveSettingsAt is SaveSettings for a caller that edited the document as it was at revision *expect (nil: it did not
// say, and the save goes through). If another save came in since, nothing is stored and the error is a KindConflict; the
// returned settings and revision are then the current ones. On success they are the saved document and its new revision.
func (c *Core) SaveSettingsAt(ctx context.Context, actor string, expect *int64, s Settings) (Settings, int64, error) {
	n, err := s.NormalizeFor(ctx, c.Decider)
	if err == nil {
		// Only here, never in NormalizeLinks: that also runs when the stored settings are loaded, where an error would put every
		// setting back to its default.
		err = checkLinksForSave(n.Links)
	}
	if err != nil {
		return Settings{}, 0, Errf(KindInvalid, "%v", err)
	}
	c.settings.save.Lock()
	defer c.settings.save.Unlock()
	old, rev := c.SettingsAt()
	if expect != nil && *expect != rev {
		return old, rev, Errf(KindConflict, "someone else changed the settings since you opened them")
	}
	next := rev + 1
	data, err := c.storedSettings(n, next)
	if err != nil {
		return Settings{}, 0, err
	}
	apply := func(opts ...store.WriteOption) error {
		if err := c.Store.PutSettings(ctx, c.OrgID, data, c.Now(), opts...); err != nil {
			return err
		}
		c.settings.mu.Lock()
		c.settings.s, c.settings.rev, c.settings.ok = n, next, true
		c.settings.mu.Unlock()
		return nil
	}
	// A change to the settings (above all the decider, which the server will call) is recorded in the same
	// transaction as the change, and does not happen if it cannot be recorded.
	if d := SettingsDiff(old, n); d != "" {
		if err := c.AuditedWrite(apply(store.WithAudit(c.AuditRow(c.OrgID, actor, "settings-changed", "settings", c.OrgID, d))), "settings-changed"); err != nil {
			return Settings{}, 0, err
		}
	} else if err := apply(); err != nil {
		return Settings{}, 0, err
	}
	if c.OnSettings != nil {
		c.OnSettings(n)
	}
	return n, next, nil
}

func SettingsDiff(a, b Settings) string {
	var d []string
	add := func(name string, x, y any) {
		if fmt.Sprint(x) != fmt.Sprint(y) {
			d = append(d, fmt.Sprintf("%s %v → %v", name, x, y))
		}
	}
	add("snapshot every (min)", a.SnapshotMinutes, b.SnapshotMinutes)
	add("retention (days)", a.RetentionDays, b.RetentionDays)
	add("history size limit (MB)", a.MaxHistoryMB, b.MaxHistoryMB)
	add("tombstone retention (days)", a.TombstoneRetentionDays, b.TombstoneRetentionDays)
	add("event retention (days)", a.EventRetentionDays, b.EventRetentionDays)
	add("consistency check (min)", a.ConsistencyMinutes, b.ConsistencyMinutes)
	add("stale after (beats)", a.StaleAfterBeats, b.StaleAfterBeats)
	add("quiet link (s)", a.FlowStaleSeconds, b.FlowStaleSeconds)
	add("measure every (s)", a.MeasureSeconds, b.MeasureSeconds)
	add("measurement targets", len(a.ProbeTargets), len(b.ProbeTargets))
	add("measure the addresses clusters call most", a.MeasureObserved, b.MeasureObserved)
	d = append(d, linksDiff(a.Links, b.Links)...)
	if a.DeciderURL != b.DeciderURL {
		if b.DeciderURL == "" {
			d = append(d, "external decider removed")
		} else {
			// Only the host: the rest of the address may carry a secret.
			host := ""
			if u, err := url.Parse(b.DeciderURL); err == nil {
				host = u.Hostname()
			}
			d = append(d, "external decider set ("+host+")")
		}
	}
	if a.DeciderSecret != b.DeciderSecret {
		switch {
		case b.DeciderSecret == "":
			d = append(d, "decider secret removed")
		case a.DeciderSecret == "":
			d = append(d, "decider secret set")
		default:
			d = append(d, "decider secret changed")
		}
	}
	// Which images clusters are told to pull is a supply-chain decision, so every change is recorded with both values.
	shown := func(v string) string {
		if v == "" {
			return "(none)"
		}
		return v
	}
	for _, c := range [][3]string{{"image registry", a.ImageRegistry, b.ImageRegistry}, {"image tag", a.ImageTag, b.ImageTag}, {"image digest", a.ImageDigest, b.ImageDigest}} {
		if c[1] != c[2] {
			d = append(d, fmt.Sprintf("%s %s → %s", c[0], shown(c[1]), shown(c[2])))
		}
	}
	if a.ServerClusterID != b.ServerClusterID {
		d = append(d, fmt.Sprintf("the server's cluster %s → %s", shown(a.ServerClusterID), shown(b.ServerClusterID)))
	}
	return strings.Join(d, "; ")
}

// linkIDRe is what a cluster id in a linked pair may look like: letters, digits, dot, underscore and hyphen, starting with a letter
// or digit, at most 64 characters. Real ids (cl-3f2b6c1e9a) fit, and it keeps control characters, separators (the credential row
// of a pair joins its two ids with one) and anything long out of the audit trail, the notes and the metric label matching.
var linkIDRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// checkLinksForSave is the extra checks a saved list of pairs must pass, beyond NormalizeLinks: well-formed ids, and no cluster
// in more pairs than one agent's peer list holds (link.MaxPeers; the rest would never be measured).
func checkLinksForSave(links []LinkSetting) error {
	pairs := map[string]int{}
	for _, l := range links {
		for _, id := range []string{l.A, l.B} {
			if !linkIDRe.MatchString(id) {
				return fmt.Errorf("%q is not a cluster id: use letters, digits, dot, underscore and hyphen, up to 64 characters", shortID(id))
			}
			pairs[id]++
		}
	}
	for id, n := range pairs {
		if n > link.MaxPeers {
			return fmt.Errorf("cluster %s is in %d linked pairs; an agent measures at most %d peers", id, n, link.MaxPeers)
		}
	}
	return nil
}

// usableStoredLinks drops, with a warning, the stored pairs that NormalizeLinks or the id check would refuse, one by one, and the
// pairs past the limit, so that one bad pair never makes the organisation lose the rest of its settings.
func (c *Core) usableStoredLinks(in []LinkSetting) []LinkSetting {
	if len(in) == 0 {
		return in
	}
	out := make([]LinkSetting, 0, len(in))
	for _, l := range in {
		l.A, l.B = strings.TrimSpace(l.A), strings.TrimSpace(l.B)
		var err error
		if !linkIDRe.MatchString(l.A) || !linkIDRe.MatchString(l.B) {
			err = fmt.Errorf("a cluster id that is not letters, digits, dot, underscore and hyphen")
		} else {
			_, err = NormalizeLinks([]LinkSetting{l})
		}
		if err != nil {
			c.Log.Warn("a stored linked cluster pair is dropped", "org", c.OrgID, "a", shortID(l.A), "b", shortID(l.B), "err", err)
			continue
		}
		out = append(out, l)
	}
	if len(out) > maxLinks {
		c.Log.Warn("more stored linked cluster pairs than allowed; the rest are dropped", "org", c.OrgID, "kept", maxLinks)
		out = out[:maxLinks]
	}
	return out
}

// NsNameRe is what a Kubernetes namespace name may look like. Consent and telemetry intents each check one.
var NsNameRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)

// shortID bounds an id for a message or log line.
func shortID(id string) string {
	if r := []rune(id); len(r) > 64 {
		return string(r[:64]) + "..."
	}
	return strings.ToValidUTF8(id, "?")
}

// maxLinksDiffEntries bounds how many pair changes one audit row spells out.
const maxLinksDiffEntries = 10

// linksDiff lists what changed between two lists of pairs, for the audit row: pairs added and removed, and for a pair kept, each
// choice that changed (via, noProbe, throughput on or off, its interval and its budget). Throughput tests load the link, so a
// pair gaining them, or a larger budget, must show. Ids only, no secrets, at most maxLinksDiffEntries entries and a count of the
// rest. Both lists are compared by pair, whatever their order.
func linksDiff(a, b []LinkSetting) []string {
	key := func(l LinkSetting) string { return shortID(min(l.A, l.B)) + "/" + shortID(max(l.A, l.B)) }
	old := map[string]LinkSetting{}
	for _, l := range a {
		old[key(l)] = l
	}
	cur := map[string]LinkSetting{}
	for _, l := range b {
		cur[key(l)] = l
	}
	var entries []string
	for _, k := range SortedKeys(cur) {
		n := cur[k]
		o, had := old[k]
		if !had {
			entries = append(entries, "pair "+k+" added"+linkBrief(n))
			continue
		}
		var ch []string
		if o.Via != n.Via {
			ch = append(ch, fmt.Sprintf("via %s → %s", orFollow(string(o.Via)), orFollow(string(n.Via))))
		}
		if o.NoProbe != n.NoProbe {
			ch = append(ch, fmt.Sprintf("noProbe %t → %t", o.NoProbe, n.NoProbe))
		}
		switch ot, nt := o.Throughput, n.Throughput; {
		case ot == nil && nt != nil:
			ch = append(ch, "throughput off → on"+throughputBrief(nt))
		case ot != nil && nt == nil:
			ch = append(ch, "throughput on → off")
		case ot != nil && nt != nil:
			if ot.IntervalMinutes != nt.IntervalMinutes {
				ch = append(ch, fmt.Sprintf("throughput interval (min) %d → %d", ot.IntervalMinutes, nt.IntervalMinutes))
			}
			if ot.BudgetMB != nt.BudgetMB {
				ch = append(ch, fmt.Sprintf("throughput budget (MB) %d → %d", ot.BudgetMB, nt.BudgetMB))
			}
		}
		if len(ch) > 0 {
			entries = append(entries, "pair "+k+": "+strings.Join(ch, ", "))
		}
	}
	for _, k := range SortedKeys(old) {
		if _, ok := cur[k]; !ok {
			entries = append(entries, "pair "+k+" removed")
		}
	}
	if len(entries) > maxLinksDiffEntries {
		more := len(entries) - maxLinksDiffEntries
		entries = append(entries[:maxLinksDiffEntries:maxLinksDiffEntries], fmt.Sprintf("and %d more linked pair changes", more))
	}
	return entries
}

func orFollow(via string) string {
	if via == "" {
		return "follow traffic"
	}
	return via
}

// linkBrief is what a new pair asks for beyond the passive metrics.
func linkBrief(l LinkSetting) string {
	var p []string
	if l.Via != "" {
		p = append(p, "via "+string(l.Via))
	}
	if l.NoProbe {
		p = append(p, "no probe")
	}
	if l.Throughput != nil {
		p = append(p, "throughput on"+throughputBrief(l.Throughput))
	}
	if len(p) == 0 {
		return ""
	}
	return " (" + strings.Join(p, ", ") + ")"
}

func throughputBrief(t *LinkThroughput) string {
	every, budget := "the cluster's interval", "the cluster's budget"
	if t.IntervalMinutes != 0 {
		every = fmt.Sprintf("every %d min", t.IntervalMinutes)
	}
	if t.BudgetMB != 0 {
		budget = fmt.Sprintf("budget %d MB", t.BudgetMB)
	}
	return " (" + every + ", " + budget + ")"
}

// DiscardSealedSettings is the recovery from a lost sealing key: if this organisation's stored settings hold a sealed decider secret, which can no
// longer be opened, the external decider is cleared (its address too, so that nothing is sent unsigned) and the rest is kept. It reports whether
// anything was cleared.
func (c *Core) DiscardSealedSettings(ctx context.Context) (bool, error) {
	data, err := c.Store.GetSettings(ctx, c.OrgID)
	if err != nil || data == nil {
		return false, err
	}
	var st StoredSettings
	if err := json.Unmarshal(data, &st); err != nil {
		return false, nil
	}
	if !sealedText(st.DeciderSecret) {
		return false, nil
	}
	st.DeciderURL, st.DeciderSecret = "", ""
	body, err := json.Marshal(st)
	if err != nil {
		return false, err
	}
	return true, c.Store.PutSettings(ctx, c.OrgID, body, c.Now())
}

func sealedText(s string) bool { return strings.HasPrefix(s, "sealed:v1:") }
