package collect

import (
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
)

func revTemplate() corev1.PodTemplateSpec {
	return corev1.PodTemplateSpec{
		ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": "cart"}, Annotations: map[string]string{"checksum/config": "abc"}},
		Spec: corev1.PodSpec{
			InitContainers: []corev1.Container{{Name: "init", Image: "busybox", Env: []corev1.EnvVar{{Name: "MODE", Value: "migrate"}}}},
			Containers: []corev1.Container{{
				Name: "cart", Image: "ghcr.io/acme/cart:1.4", Command: []string{"run"},
				Env: []corev1.EnvVar{{Name: "DB_PASSWORD", Value: "hunter2"}, {Name: "DB_HOST", ValueFrom: &corev1.EnvVarSource{ConfigMapKeyRef: &corev1.ConfigMapKeySelector{
					LocalObjectReference: corev1.LocalObjectReference{Name: "cart-cfg"}, Key: "host"}}}},
				EnvFrom:   []corev1.EnvFromSource{{SecretRef: &corev1.SecretEnvSource{LocalObjectReference: corev1.LocalObjectReference{Name: "cart-secret"}}}},
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{"cpu": resource.MustParse("100m")}},
			}},
			Volumes:      []corev1.Volume{{Name: "tls", VolumeSource: corev1.VolumeSource{Secret: &corev1.SecretVolumeSource{SecretName: "cart-tls"}}}},
			NodeSelector: map[string]string{"kubernetes.io/arch": "arm64"},
		},
	}
}

// changed names the hashes of b that differ from a's.
func changed(a, b *ikhnosv1.TemplateRevision) string {
	var out []string
	for _, x := range []struct {
		name string
		a, b string
	}{{"env_names", a.EnvNames, b.EnvNames}, {"env_values", a.EnvValues, b.EnvValues}, {"config", a.ConfigSources, b.ConfigSources},
		{"annotations", a.Annotations, b.Annotations}, {"other", a.Other, b.Other}} {
		if x.a == "" || x.b == "" {
			out = append(out, x.name+":empty")
		} else if x.a != x.b {
			out = append(out, x.name)
		}
	}
	if a.RestartedAt.String() != b.RestartedAt.String() {
		out = append(out, "restarted")
	}
	return strings.Join(out, ",")
}

func TestTemplateRevisionTellsOnlyWhatChanged(t *testing.T) {
	base := templateRevision(revTemplate(), 3)
	if base.Generation != 3 || base.KeyId == "" || base.EnvCount != 3 || base.ConfigCount != 3 {
		t.Fatalf("revision = %+v; want generation 3, a key, 3 variables (DB_PASSWORD, DB_HOST, MODE) and 3 sources", base)
	}
	if c := changed(base, templateRevision(revTemplate(), 3)); c != "" {
		t.Errorf("the same template reads as changed: %s", c)
	}
	for _, tc := range []struct {
		name string
		edit func(*corev1.PodTemplateSpec)
		want string
	}{
		{"a value", func(p *corev1.PodTemplateSpec) { p.Spec.Containers[0].Env[0].Value = "hunter3" }, "env_values"},
		{"the order of the variables", func(p *corev1.PodTemplateSpec) {
			e := p.Spec.Containers[0].Env
			e[0], e[1] = e[1], e[0]
		}, ""},
		{"a variable added", func(p *corev1.PodTemplateSpec) {
			p.Spec.Containers[0].Env = append(p.Spec.Containers[0].Env, corev1.EnvVar{Name: "NEW", Value: "1"})
		}, "env_names,env_values"},
		{"an init container's variable", func(p *corev1.PodTemplateSpec) { p.Spec.InitContainers[0].Env[0].Value = "seed" }, "env_values"},
		{"another Secret mounted", func(p *corev1.PodTemplateSpec) { p.Spec.Volumes[0].Secret.SecretName = "cart-tls-2" }, "config"},
		{"another ConfigMap read", func(p *corev1.PodTemplateSpec) {
			p.Spec.Containers[0].Env[1].ValueFrom.ConfigMapKeyRef.Name = "cart-cfg-2"
		}, "env_values,config"},
		{"an annotation", func(p *corev1.PodTemplateSpec) { p.Annotations["checksum/config"] = "def" }, "annotations"},
		{"a rollout restart", func(p *corev1.PodTemplateSpec) { p.Annotations[restartAnnotation] = "2026-12-20T10:00:00Z" }, "restarted"},
		{"the command", func(p *corev1.PodTemplateSpec) { p.Spec.Containers[0].Command = []string{"run", "--fast"} }, "other"},
		{"a probe", func(p *corev1.PodTemplateSpec) {
			p.Spec.Containers[0].ReadinessProbe = &corev1.Probe{ProbeHandler: corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: []string{"true"}}}}
		}, "other"},
		{"an init container's image", func(p *corev1.PodTemplateSpec) { p.Spec.InitContainers[0].Image = "busybox:2" }, "other"},
		// Sent as they are, and compared by the server: not in any hash.
		{"the image", func(p *corev1.PodTemplateSpec) { p.Spec.Containers[0].Image = "ghcr.io/acme/cart:1.5" }, ""},
		{"the resources", func(p *corev1.PodTemplateSpec) {
			p.Spec.Containers[0].Resources.Requests["cpu"] = resource.MustParse("200m")
		}, ""},
		{"the node selector", func(p *corev1.PodTemplateSpec) { p.Spec.NodeSelector = nil }, ""},
	} {
		tmpl := revTemplate()
		tc.edit(&tmpl)
		if got := changed(base, templateRevision(tmpl, 4)); got != tc.want {
			t.Errorf("%s: changed %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestTemplateRevisionCarriesNoneOfTheTemplate(t *testing.T) {
	tmpl := revTemplate()
	tmpl.Annotations[restartAnnotation] = "2026-12-20T10:00:00Z"
	b, err := protojson.Marshal(templateRevision(tmpl, 1))
	if err != nil {
		t.Fatal(err)
	}
	for _, leak := range []string{"DB_PASSWORD", "hunter2", "DB_HOST", "MODE", "migrate", "cart-cfg", "cart-secret", "cart-tls", "checksum", "abc", "run", "kubectl.kubernetes.io"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("%q is in the revision %s", leak, b)
		}
	}
}

// The transform sees the whole template and keeps only its revision; the snapshot reads it back and no annotation of
// its own is left on the template for anything else to read.
func TestStrippedWorkloadCarriesItsRevision(t *testing.T) {
	d := &appsv1.Deployment{ObjectMeta: metav1.ObjectMeta{Name: "cart", Namespace: "shop", Generation: 7}, Spec: appsv1.DeploymentSpec{Template: revTemplate()}}
	out, _ := stripDeployment(d)
	tmpl := out.(*appsv1.Deployment).Spec.Template
	if len(tmpl.Spec.Containers[0].Env) != 0 || len(tmpl.Spec.Volumes) != 0 {
		t.Fatalf("the stripped template still carries %+v", tmpl.Spec)
	}
	rev, ann := takeRevision(tmpl.Annotations)
	if rev == nil || rev.Generation != 7 || rev.EnvCount != 3 || rev.Other == "" {
		t.Fatalf("revision = %+v", rev)
	}
	if _, ok := ann[revisionAnnotation]; ok {
		t.Error("the revision annotation is still on the template")
	}
	for _, x := range []any{&appsv1.StatefulSet{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Spec: appsv1.StatefulSetSpec{Template: revTemplate()}},
		&appsv1.DaemonSet{ObjectMeta: metav1.ObjectMeta{Generation: 2}, Spec: appsv1.DaemonSetSpec{Template: revTemplate()}}} {
		var tm corev1.PodTemplateSpec
		switch o := x.(type) {
		case *appsv1.StatefulSet:
			s, _ := stripStatefulSet(o)
			tm = s.(*appsv1.StatefulSet).Spec.Template
		case *appsv1.DaemonSet:
			s, _ := stripDaemonSet(o)
			tm = s.(*appsv1.DaemonSet).Spec.Template
		}
		if r, _ := takeRevision(tm.Annotations); r == nil || r.Generation != 2 {
			t.Errorf("%T: revision = %+v", x, r)
		}
	}
}

func TestSnapshotSendsTheRevision(t *testing.T) {
	c, _ := start(t, 2)
	for _, w := range c.Snapshot().Workloads {
		if w.Name != "cart" {
			continue
		}
		if w.Revision == nil || w.Revision.EnvCount != 1 || w.Revision.KeyId != revisionKeyID() || w.Revision.EnvNames == "" {
			t.Fatalf("cart's revision = %+v", w.Revision)
		}
		return
	}
	t.Fatal("no cart in the snapshot")
}

// The key is derived from the agent's secret when it is given one, before any hash: an agent restarted with the same
// secret makes the same hashes.
func TestTheRevisionKeyComesFromTheAgentsSecret(t *testing.T) {
	a, b, c := newRevKey([]byte("secret one")), newRevKey([]byte("secret one")), newRevKey([]byte("secret two"))
	if a.id != b.id || string(a.key) != string(b.key) || a.id == c.id {
		t.Errorf("keys: %s %s %s", a.id, b.id, c.id)
	}
	if strings.Contains(a.id, "secret") || len(a.id) != 8 {
		t.Errorf("key id %q", a.id)
	}
}
