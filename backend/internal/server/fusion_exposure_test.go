package server

import (
	"context"
	"strings"
	"testing"

	"ikhnos/internal/accounts"
	"ikhnos/internal/kernel"
)

// exposerKube is the fake cluster with the gateway's Service in it, readable and changeable: what a server whose Role can
// patch that Service has. The plain fakeKube stands for one that cannot.
type exposerKube struct {
	*fakeKube
	svcType   string
	exposed   []string // the types the Service was changed to, in order
	exposeErr error
}

func (k *exposerKube) Service(_ context.Context, name string) (kernel.KubeService, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if name != "ikhnos-fusion-central" {
		return kernel.KubeService{}, kernel.ErrKubeNotFound
	}
	svc := kernel.KubeService{Type: k.svcType, Port: 4317}
	if k.svcType == "NodePort" {
		svc.NodePort = 31317
	}
	return svc, nil
}

func (k *exposerKube) ExposeService(_ context.Context, name, typ string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.exposeErr != nil {
		return k.exposeErr
	}
	if name != "ikhnos-fusion-central" {
		return kernel.ErrKubeNotFound
	}
	k.exposed = append(k.exposed, typ)
	k.svcType = typ
	return nil
}

func TestFusionGatewayIsOpenedToOtherClustersFromThePage(t *testing.T) {
	a := newAdminRig(t)
	_, admin := a.user(t, "alex", accounts.RoleAdmin)
	_, viewer := a.user(t, "vera", accounts.RoleViewer)
	open := func(typ string, cookie string) (int, map[string]any, string) {
		r := a.do("PUT", "/api/v1/fusion/exposure", map[string]any{"type": typ}, withCookie(cookie))
		if r.Code != 200 {
			return r.Code, nil, r.Body.String()
		}
		return r.Code, r.json(t), r.Body.String()
	}
	if code, _, body := open("NodePort", admin); code != 409 {
		t.Fatalf("no switch: %d %s", code, body)
	}

	f, plain := newFusion(t, a)
	k := &exposerKube{fakeKube: plain, svcType: "ClusterIP"}
	f.Kube = k
	a.a.Fusion = f
	plain.settings = map[string]string{"central.orgId": "org-1"}

	central := a.do("GET", "/api/v1/fusion", nil, withCookie(admin)).json(t)["central"].(map[string]any)
	if central["serviceType"] != "ClusterIP" || central["canExpose"] != true || central["exposed"] != false {
		t.Fatalf("before: %v", central)
	}
	code, doc, body := open("NodePort", admin)
	if code != 200 {
		t.Fatalf("open: %d %s", code, body)
	}
	if strings.Join(k.exposed, ",") != "NodePort" || plain.settings["central.serviceType"] != "NodePort" {
		t.Errorf("exposed %v, settings %v", k.exposed, plain.settings)
	}
	// The answer reads the Service again: what it shows is the node port, not the read from before the change.
	if c := doc["central"].(map[string]any); c["serviceType"] != "NodePort" {
		t.Errorf("answer: %v", c)
	}
	// Asked again, nothing is changed again.
	if code, _, body := open("NodePort", admin); code != 200 || len(k.exposed) != 1 {
		t.Errorf("again: %d %s, exposed %v", code, body, k.exposed)
	}
	if code, _, _ := open("LoadBalancer", admin); code != 200 || strings.Join(k.exposed, ",") != "NodePort,LoadBalancer" || plain.settings["central.serviceType"] != "LoadBalancer" {
		t.Errorf("to a load balancer: %d, exposed %v, settings %v", code, k.exposed, plain.settings)
	}
	rows, _ := a.a.C.Store.AuditSince(context.Background(), 0, 500)
	audited := 0
	for _, e := range rows {
		if e.Action == "fusion-exposure-changed" {
			audited++
		}
	}
	if audited != 3 {
		t.Errorf("audited %d changes, want 3", audited)
	}

	for _, typ := range []string{"ClusterIP", "ExternalName", ""} {
		if code, _, body := open(typ, admin); code != 400 {
			t.Errorf("type %q: %d %s", typ, code, body)
		}
	}
	if code, _, _ := open("NodePort", viewer); code != 403 {
		t.Errorf("viewer: %d", code)
	}

	// A Role from before the server could patch the Service: what to do, said as such.
	k.exposeErr = kernel.ErrKubeForbidden
	k.svcType = "ClusterIP"
	if code, _, body := open("NodePort", admin); code != 409 || !strings.Contains(body, "upgrade the server chart") {
		t.Errorf("old Role: %d %s", code, body)
	}
	k.exposeErr = nil

	// FUSION not managed by the server (no settings): an upgrade would undo it, so the Service is left alone.
	plain.settings = nil
	before := len(k.exposed)
	if code, _, body := open("NodePort", admin); code != 409 || !strings.Contains(body, "fusion.central.service.type") || len(k.exposed) != before {
		t.Errorf("unmanaged: %d %s, exposed %v", code, body, k.exposed)
	}

	// A server that cannot change a Service at all says so before anyone tries.
	f.Kube = plain
	plain.settings = map[string]string{}
	if c := a.do("GET", "/api/v1/fusion", nil, withCookie(admin)).json(t)["central"].(map[string]any); c["canExpose"] != false {
		t.Errorf("no exposer: %v", c)
	}
	if code, _, _ := open("NodePort", admin); code != 409 {
		t.Errorf("no exposer: %d", code)
	}
}
