package model

// Running says whether any of this workload runs in its cluster right now. The same rule is written once more for the
// page, in src/lib/running.ts (isRunning), and both are checked against the shared cases in tests/running_cases.json, so
// the server and the page never disagree on which services are "not running here".
//
// A workload is NOT running here when it has no pod in this cluster: it wants no replica at all (Replicas == 0: scaled
// to zero, or a DaemonSet whose node selector matches no node of this cluster), or none of its pods exists. A workload
// with at least one pod is a service of this cluster, whatever state the pod is in: Pending (even never scheduled),
// crashing, killed for memory or failing its readiness probe; those keep their own unhealthy status, which is an outage
// to see.
//
// The point of the rule is that people deploy the same workloads to several clusters and leave some of them off on
// purpose in some clusters; such a workload is not a service of that cluster, and showing it there makes a service that
// runs in one cluster look as if it ran in all of them. Services only exist at the Services access level, where the
// agent reads pods too, so an empty Pods list here really means no pod (the page also treats missing counts as running).
func (s Service) Running() bool {
	if s.Replicas == 0 {
		return false
	}
	return s.ReadyReplicas > 0 || len(s.NodeIDs) > 0 || len(s.Pods) > 0
}
