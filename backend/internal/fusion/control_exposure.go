package fusion

import (
	"context"
	"errors"

	"ikhnos/internal/kernel"
)

// ExposureSettingKey is the key of FUSION's settings that holds the gateway Service's type once the server has opened it to
// other clusters. The chart reads it back on every upgrade (fusion.centralServiceType), so a `helm upgrade` keeps what was
// chosen here instead of putting central.service.type back over it.
const ExposureSettingKey = "central.serviceType"

// ExposureRequest is the body of PUT .../fusion/exposure.
type ExposureRequest struct {
	// Type is how other clusters reach the gateway: NodePort (a port on every node of this cluster) or LoadBalancer (an
	// address of its own, from the cluster's load balancer provider).
	Type string `json:"type"`
}

// SetExposure opens the gateway to other clusters: it changes its Service's type in place (no pod restarts, and the cluster
// address stays) and keeps the choice in FUSION's settings for the next upgrade. Where other clusters dial is recorded
// separately, as the central operator's address: a node port has as many addresses as the cluster has nodes, and only a
// person can say which of them the other clusters reach. Safe to repeat.
func (f *FusionControl) SetExposure(ctx context.Context, c *Service, actor, typ string) error {
	if f == nil {
		return kernel.Errf(kernel.KindConflict, "FUSION is not available here")
	}
	if typ != "NodePort" && typ != "LoadBalancer" {
		return kernel.Errf(kernel.KindInvalid, "type is NodePort or LoadBalancer")
	}
	f.switchMu.Lock()
	defer f.switchMu.Unlock()
	if f.Org != "" && c.OrgID != f.Org {
		return kernel.Errf(kernel.KindForbidden, "FUSION belongs to this server's main organisation, which is the only one that can open it to other clusters")
	}
	exp, ok := f.Kube.(kernel.ServiceExposer)
	rk, why := f.retentionKube()
	if !ok || why != "" {
		return kernel.Errf(kernel.KindConflict, "This server cannot change FUSION's gateway. Run the kubectl command instead, and set fusion.central.service.type in the server chart's values.")
	}
	// Only a FUSION the server manages has settings to keep the choice in. Without them the next upgrade would quietly undo it,
	// so the Service is not touched either.
	settings, err := rk.Settings(ctx, f.settingsName())
	if errors.Is(err, kernel.ErrKubeNotFound) {
		return kernel.Errf(kernel.KindConflict, "FUSION is not managed by this server, so a change here would not outlast an upgrade. Set fusion.central.service.type in the server chart's values.")
	}
	if err != nil {
		return kubeFail("read FUSION's settings", err)
	}
	if svc := f.GatewayService(ctx); svc == nil || svc.Type != typ {
		if err := exp.ExposeService(ctx, f.ServiceName(), typ); err != nil {
			return exposeFail(err)
		}
	}
	f.ForgetGatewayService() // the next read shows the node port, or the load balancer on its way
	if settings[ExposureSettingKey] != typ {
		if err := rk.PatchSettings(ctx, f.settingsName(), map[string]string{ExposureSettingKey: typ}); err != nil {
			return kernel.Errf(kernel.KindConflict, "The gateway is open, but the choice could not be kept for the next upgrade (%v). Set fusion.central.service.type=%s in the server chart's values.", err, typ)
		}
	}
	c.Audit(ctx, actor, "fusion-exposure-changed", "fusion", f.Name, "service type "+typ)
	return nil
}

// CanExpose is whether this server can open the gateway's Service itself, as far as it can tell without trying: its KubeAPI
// can change a Service and has FUSION's settings to keep the choice in. The Role, and whether the settings exist, are found
// out when it tries (SetExposure says what to do then).
func (f *FusionControl) CanExpose() bool {
	if f == nil {
		return false
	}
	_, ok := f.Kube.(kernel.ServiceExposer)
	_, why := f.retentionKube()
	return ok && why == ""
}

// exposeFail says why the Service could not be changed. A Role from before the server could change it has only "get" on it:
// that is said as what to do, not as a refusal.
func exposeFail(err error) error {
	if errors.Is(err, kernel.ErrKubeForbidden) {
		return kernel.Errf(kernel.KindConflict, "This server is not allowed to change FUSION's gateway yet: upgrade the server chart (its Role gains that), or run the kubectl command instead.")
	}
	return kubeFail("open FUSION's gateway", err)
}
