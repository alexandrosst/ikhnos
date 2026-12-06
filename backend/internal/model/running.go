package model

// Running says whether any of this workload runs in its cluster right now. The same rule is written once more for the
// page, in src/lib/running.ts (isRunning), and both are checked against the shared cases in tests/running_cases.json, so
// the server and the page never disagree on which services are "not running here".
//
// A workload is NOT running when:
//   - it wants no replica at all (Replicas == 0: scaled to zero, or a DaemonSet whose node selector matches no node of
//     this cluster), or
//   - it has no ready replica AND no pod of it is on a node: there is no pod at all, or only pods that were never
//     scheduled (Pending, with no node).
//
// Everything else is running, including a workload whose pods are on nodes but crash, are killed for memory or fail
// their readiness probe: that is an outage, and it must stay visible with its unhealthy status. A pod with no known node
// but a phase past Pending counts as on a node, because its node can simply be outside the agent's scope.
//
// The point of the rule is that people deploy the same workloads to several clusters and leave some of them off on
// purpose in some clusters; such a workload is not a service of that cluster, and showing it there makes a service that
// runs in one cluster look as if it ran in all of them. Services only exist at the Services access level, where the
// agent reads pods too, so an empty Pods list here really means no pod (the page also treats missing counts as running).
func (s Service) Running() bool {
	if s.Replicas == 0 {
		return false
	}
	if s.ReadyReplicas > 0 || len(s.NodeIDs) > 0 {
		return true
	}
	for _, p := range s.Pods {
		if p.NodeID != "" || p.Phase != "Pending" {
			return true
		}
	}
	return false
}
