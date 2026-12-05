package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"log/slog"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const bootstrapName = "ikhnos-controller-bootstrap"

func (g *rig) bootstrapMap(spec string) {
	g.t.Helper()
	cm := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: bootstrapName, Namespace: ns}, Data: map[string]string{BootstrapKey: spec}}
	if _, err := g.kube.CoreV1().ConfigMaps(ns).Create(context.Background(), cm, metav1.CreateOptions{}); err != nil {
		g.t.Fatal(err)
	}
	g.r.BootstrapConfigMap = bootstrapName
}

func (g *rig) setBootstrap(spec string) {
	g.t.Helper()
	cm, err := g.kube.CoreV1().ConfigMaps(ns).Get(context.Background(), bootstrapName, metav1.GetOptions{})
	if err != nil {
		g.t.Fatal(err)
	}
	cm.Data[BootstrapKey] = spec
	if _, err := g.kube.CoreV1().ConfigMaps(ns).Update(context.Background(), cm, metav1.UpdateOptions{}); err != nil {
		g.t.Fatal(err)
	}
}

const goodBootstrap = `{"server":{"address":"ikhnos.example.com:8443","caPin":"sha256/AbCd=="},"enrollment":{"tokenSecretRef":{"name":"ikhnos-enrollment"}},"accessTier":1}`

func TestTheBootstrapMakesTheResourceOnceAndSaysSo(t *testing.T) {
	g := newRig(t)
	var logs strings.Builder
	g.r.Log = slog.New(slog.NewTextHandler(&logs, nil))
	g.bootstrapMap(goodBootstrap)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	u := g.get("default")
	spec := u.Object["spec"].(map[string]any)
	if spec["accessTier"] != int64(1) && spec["accessTier"] != float64(1) {
		t.Errorf("accessTier = %v", spec["accessTier"])
	}
	if got := spec["server"].(map[string]any)["address"]; got != "ikhnos.example.com:8443" {
		t.Errorf("address = %v", got)
	}
	cm, _ := g.kube.CoreV1().ConfigMaps(ns).Get(context.Background(), bootstrapName, metav1.GetOptions{})
	if cm.Annotations[BootstrapApplied] == "" {
		t.Fatal("the ConfigMap does not say the agent was asked for")
	}

	// A person deletes the resource: it is not made again, because the same text has already been asked for.
	if err := g.dyn.Resource(GVR).Namespace(ns).Delete(context.Background(), "default", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(context.Background(), "default", metav1.GetOptions{}); err == nil {
		t.Fatal("a deleted resource was made again from a bootstrap that had been applied")
	}
	if !strings.Contains(logs.String(), "not asked for again") || !strings.Contains(logs.String(), BootstrapApplied) {
		t.Errorf("the controller did not say why there is no agent, and how to ask again; it logged: %q", logs.String())
	}
}

func TestANewBootstrapChangesWhatItStatesAndKeepsTheRest(t *testing.T) {
	g := newRig(t)
	g.bootstrapMap(goodBootstrap)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	// A person has since turned telemetry on in the resource.
	u := g.get("default")
	u.Object["spec"].(map[string]any)["telemetry"] = map[string]any{"signals": map[string]any{"resourceUsage": true}}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Update(context.Background(), u, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	// The command is run again, for tier 0 and without the first one's accessTier line replaced by anything else.
	g.setBootstrap(`{"server":{"address":"ikhnos.example.com:8443","caPin":"sha256/AbCd=="},"enrollment":{"tokenSecretRef":{"name":"ikhnos-enrollment"}},"accessTier":0}`)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	spec := g.get("default").Object["spec"].(map[string]any)
	if tier := spec["accessTier"]; tier != int64(0) && tier != float64(0) {
		t.Errorf("accessTier = %v, want 0", tier)
	}
	if _, ok := spec["telemetry"]; !ok {
		t.Error("the telemetry a person set was removed by a second bootstrap")
	}
	// And a field the second one no longer states is removed from the resource.
	g.setBootstrap(`{"server":{"address":"ikhnos.example.com:8443","caPin":"sha256/AbCd=="},"enrollment":{"tokenSecretRef":{"name":"ikhnos-enrollment"}}}`)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := g.get("default").Object["spec"].(map[string]any)["accessTier"]; ok {
		t.Error("accessTier stayed after a bootstrap that does not state it")
	}
}

func TestABootstrapThatCannotBeInstalledFromIsAnErrorAndIsNotRecorded(t *testing.T) {
	g := newRig(t)
	g.bootstrapMap(`{"server":{"address":"no-port","caPin":"sha256/x"}}`)
	err := g.r.Bootstrap(context.Background())
	if err == nil || !strings.Contains(err.Error(), "host:port") {
		t.Fatalf("err = %v", err)
	}
	cm, _ := g.kube.CoreV1().ConfigMaps(ns).Get(context.Background(), bootstrapName, metav1.GetOptions{})
	if cm.Annotations[BootstrapApplied] != "" {
		t.Error("an invalid bootstrap was recorded as applied")
	}
	// A field the resource does not have is refused too, not dropped.
	g.setBootstrap(`{"server":{"address":"h:8443","caPin":"sha256/x"},"surprise":true}`)
	if err := g.r.Bootstrap(context.Background()); err == nil {
		t.Error("an unknown field was accepted")
	}
}

func TestWithNoBootstrapMapTheControllerAsksForNothing(t *testing.T) {
	g := newRig(t)
	g.r.BootstrapConfigMap = bootstrapName
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	g.r.BootstrapConfigMap = ""
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	list, err := g.dyn.Resource(GVR).Namespace(ns).List(context.Background(), metav1.ListOptions{})
	if err != nil || len(list.Items) != 0 {
		t.Fatalf("%v %v", list, err)
	}
}

func TestTheSameBootstrapWithANewTokenAsksForTheAgentAgain(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "old")
	g.bootstrapMap(goodBootstrap)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	// The server revoked the agent and the controller removed it.
	if err := g.dyn.Resource(GVR).Namespace(ns).Delete(context.Background(), "default", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	// The same command again, with the token it had: nothing is asked for twice.
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(context.Background(), "default", metav1.GetOptions{}); err == nil {
		t.Fatal("the same token asked for the agent again")
	}
	// A new token: the spec text is the same, and this is a new request.
	sec, _ := g.kube.CoreV1().Secrets(ns).Get(context.Background(), "ikhnos-enrollment", metav1.GetOptions{})
	sec.Data["token"] = []byte("new")
	if _, err := g.kube.CoreV1().Secrets(ns).Update(context.Background(), sec, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(context.Background(), "default", metav1.GetOptions{}); err != nil {
		t.Fatalf("a new token did not ask for the agent: %v", err)
	}
	// And the token itself is never kept: the ConfigMap holds a digest.
	cm, _ := g.kube.CoreV1().ConfigMaps(ns).Get(context.Background(), bootstrapName, metav1.GetOptions{})
	for k, v := range cm.Annotations {
		if strings.Contains(v, "new") && k != BootstrapApplied {
			t.Errorf("annotation %s = %q", k, v)
		}
	}
}

// The chart's own notes say the token Secret may be removed once the agent has enrolled. A controller that remembered what it had asked for
// only while the Secret was there made the agent again the next time it started, and put back what a person had edited.
func TestRemovingTheSpentTokenSecretDoesNotAskForTheAgentAgain(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "spent")
	g.bootstrapMap(goodBootstrap)
	ctx := context.Background()
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	// A person deletes the resource, then cleans up the Secret.
	if err := g.dyn.Resource(GVR).Namespace(ns).Delete(ctx, "default", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.kube.CoreV1().Secrets(ns).Delete(ctx, "ikhnos-enrollment", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(ctx, "default", metav1.GetOptions{}); err == nil {
		t.Fatal("the agent was asked for again because the Secret of its spent token was removed")
	}
}

func TestRemovingTheSpentTokenSecretDoesNotRevertWhatAPersonEdited(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "spent")
	g.bootstrapMap(goodBootstrap)
	ctx := context.Background()
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	// The person raises the tier in the resource itself, then removes the Secret.
	u := g.get("default")
	u.Object["spec"].(map[string]any)["accessTier"] = int64(2)
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Update(ctx, u, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.kube.CoreV1().Secrets(ns).Delete(ctx, "ikhnos-enrollment", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if got := g.get("default").Object["spec"].(map[string]any)["accessTier"]; got != int64(2) && got != float64(2) {
		t.Fatalf("what a person set in the resource was put back to the bootstrap's value: accessTier = %v", got)
	}
}

func TestAChangedSpecIsStillANewRequestWhenTheSecretIsGone(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "spent")
	g.bootstrapMap(goodBootstrap)
	ctx := context.Background()
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if err := g.kube.CoreV1().Secrets(ns).Delete(ctx, "ikhnos-enrollment", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	g.setBootstrap(strings.Replace(goodBootstrap, `"accessTier":1`, `"accessTier":2`, 1))
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if got := g.get("default").Object["spec"].(map[string]any)["accessTier"]; got != int64(2) && got != float64(2) {
		t.Fatalf("a changed spec was not carried out: accessTier = %v", got)
	}
}

// What an earlier controller wrote (one digest of the spec and the token together) still reads as "already asked for", and is rewritten in
// the form that holds when the Secret is gone.
func TestWhatAnEarlierControllerRecordedIsStillRecognised(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "spent")
	g.bootstrapMap(goodBootstrap)
	ctx := context.Background()
	// The annotation as the earlier controller wrote it.
	h := sha256.New()
	h.Write([]byte(strings.TrimSpace(goodBootstrap)))
	h.Write([]byte{0})
	h.Write([]byte("spent"))
	old := hex.EncodeToString(h.Sum(nil))
	cm, _ := g.kube.CoreV1().ConfigMaps(ns).Get(ctx, bootstrapName, metav1.GetOptions{})
	cm.Annotations = map[string]string{BootstrapApplied: old}
	if _, err := g.kube.CoreV1().ConfigMaps(ns).Update(ctx, cm, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(ctx, "default", metav1.GetOptions{}); err == nil {
		t.Fatal("a request an earlier controller had carried out was carried out again")
	}
	cm, _ = g.kube.CoreV1().ConfigMaps(ns).Get(ctx, bootstrapName, metav1.GetOptions{})
	if !strings.HasPrefix(cm.Annotations[BootstrapApplied], "v2:") {
		t.Errorf("the annotation was not rewritten: %q", cm.Annotations[BootstrapApplied])
	}
	// And now the Secret can go.
	if err := g.kube.CoreV1().Secrets(ns).Delete(ctx, "ikhnos-enrollment", metav1.DeleteOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := g.r.Bootstrap(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := g.dyn.Resource(GVR).Namespace(ns).Get(ctx, "default", metav1.GetOptions{}); err == nil {
		t.Fatal("the agent was asked for again after the Secret was removed")
	}
}

func TestTheAnnotationHoldsDigestsAndNotTheToken(t *testing.T) {
	g := newRig(t)
	g.secret("ikhnos-enrollment", "token", "ikh_very_secret")
	g.bootstrapMap(goodBootstrap)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	cm, _ := g.kube.CoreV1().ConfigMaps(ns).Get(context.Background(), bootstrapName, metav1.GetOptions{})
	if v := cm.Annotations[BootstrapApplied]; strings.Contains(v, "ikh_very_secret") || !strings.HasPrefix(v, "v2:") {
		t.Errorf("annotation = %q", v)
	}
}

// A bootstrap written when the resource still had a network-latency signal (nothing emitted it) is read without it: the resource is made,
// and does not name it. Any other field it does not have is still refused (above).
func TestABootstrapThatNamesTheRetiredNetworkLatencySignalIsReadWithoutIt(t *testing.T) {
	g := newRig(t)
	g.bootstrapMap(strings.TrimSuffix(goodBootstrap, "}") + `,"telemetry":{"signals":{"resourceUsage":true,"networkLatency":true},"destination":{"endpoint":"otel.example.com:4317"}}}`)
	if err := g.r.Bootstrap(context.Background()); err != nil {
		t.Fatal(err)
	}
	signals := g.get("default").Object["spec"].(map[string]any)["telemetry"].(map[string]any)["signals"].(map[string]any)
	if _, ok := signals["networkLatency"]; ok || signals["resourceUsage"] != true {
		t.Errorf("signals = %v", signals)
	}
}
