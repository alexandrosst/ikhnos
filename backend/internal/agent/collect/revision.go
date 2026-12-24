package collect

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"sort"
	"sync/atomic"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	ikhnosv1 "ikhnos/gen/ikhnosv1"
)

// revisionAnnotation carries a workload's TemplateRevision from the informer's transform, which sees the whole pod
// template, to the snapshot, which sees only the slim copy. It is set on the slim template's annotations, which are never
// sent (they are read for mesh markers only), and taken off again before anything reads them.
const revisionAnnotation = "ikhnos.internal/template-revision"

// restartAnnotation is what `kubectl rollout restart` sets on a pod template to have its pods replaced.
const restartAnnotation = "kubectl.kubernetes.io/restartedAt"

// revisionKey keys the template hashes, and revisionKeyID names it. The key never leaves the process: a hash of the names
// or values of environment variables cannot then be tested against guessed ones, by the server or anyone reading it.
// Hashes are comparable only under one key, so it is derived from a secret the agent keeps across restarts when it has
// one (SetRevisionKey: its private key), and is random to the process until then.
type revKey struct {
	key []byte
	id  string
}

var revisionKeyState atomic.Pointer[revKey]

func newRevKey(secret []byte) *revKey {
	m := hmac.New(sha256.New, secret)
	m.Write([]byte("ikhnos template revision key"))
	k := m.Sum(nil)
	id := sha256.Sum256(append([]byte("ikhnos template key id\x00"), k...))
	return &revKey{key: k, id: hex.EncodeToString(id[:4])}
}

func currentRevisionKey() *revKey {
	if k := revisionKeyState.Load(); k != nil {
		return k
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		panic(err) // crypto/rand does not fail on a supported platform
	}
	revisionKeyState.CompareAndSwap(nil, newRevKey(secret))
	return revisionKeyState.Load()
}

// SetRevisionKey derives the template hashes' key from secret, which must stay the same across the agent's restarts and
// never be sent (the agent's private key). Only the first call counts, and only before a hash is made: within one process
// the hashes stay comparable.
func SetRevisionKey(secret []byte) {
	if len(secret) > 0 {
		revisionKeyState.CompareAndSwap(nil, newRevKey(secret))
	}
}

// revisionKeyID names the key the hashes are made with.
func revisionKeyID() string { return currentRevisionKey().id }

func keyedHash(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return ""
	}
	m := hmac.New(sha256.New, currentRevisionKey().key)
	m.Write(b)
	return hex.EncodeToString(m.Sum(nil)[:8])
}

// templateRevision describes t without carrying any of it. generation is the workload's metadata.generation.
func templateRevision(t corev1.PodTemplateSpec, generation int64) *ikhnosv1.TemplateRevision {
	r := &ikhnosv1.TemplateRevision{Generation: generation, KeyId: revisionKeyID()}

	type envVar struct {
		Container string
		Var       corev1.EnvVar
	}
	type envFrom struct {
		Container string
		From      corev1.EnvFromSource
	}
	var names []string
	var vars []envVar
	var froms []envFrom
	sources := map[string]bool{}
	for _, cs := range [][]corev1.Container{t.Spec.InitContainers, t.Spec.Containers} {
		for _, c := range cs {
			for _, e := range c.Env {
				names = append(names, e.Name)
				vars = append(vars, envVar{c.Name, e})
				if f := e.ValueFrom; f != nil {
					if f.ConfigMapKeyRef != nil {
						sources["configmap/"+f.ConfigMapKeyRef.Name] = true
					}
					if f.SecretKeyRef != nil {
						sources["secret/"+f.SecretKeyRef.Name] = true
					}
				}
			}
			for _, f := range c.EnvFrom {
				froms = append(froms, envFrom{c.Name, f})
				if f.ConfigMapRef != nil {
					sources["configmap/"+f.ConfigMapRef.Name] = true
				}
				if f.SecretRef != nil {
					sources["secret/"+f.SecretRef.Name] = true
				}
			}
		}
	}
	for _, v := range t.Spec.Volumes {
		if v.ConfigMap != nil {
			sources["configmap/"+v.ConfigMap.Name] = true
		}
		if v.Secret != nil {
			sources["secret/"+v.Secret.SecretName] = true
		}
		if p := v.Projected; p != nil {
			for _, s := range p.Sources {
				if s.ConfigMap != nil {
					sources["configmap/"+s.ConfigMap.Name] = true
				}
				if s.Secret != nil {
					sources["secret/"+s.Secret.Name] = true
				}
			}
		}
	}
	// The names as a set: the same variable in two containers, or in another order, is the same environment.
	set := map[string]bool{}
	for _, n := range names {
		set[n] = true
	}
	uniq := make([]string, 0, len(set))
	for n := range set {
		uniq = append(uniq, n)
	}
	sort.Strings(uniq)
	// Values by container and name, so that only a change of what a variable holds reads as one, not a change of order.
	sort.SliceStable(vars, func(i, j int) bool {
		if vars[i].Container != vars[j].Container {
			return vars[i].Container < vars[j].Container
		}
		return vars[i].Var.Name < vars[j].Var.Name
	})
	r.EnvNames, r.EnvCount = keyedHash(uniq), int32(len(uniq))
	r.EnvValues = keyedHash([]any{vars, froms})
	src := make([]string, 0, len(sources))
	for s := range sources {
		src = append(src, s)
	}
	sort.Strings(src)
	r.ConfigSources, r.ConfigCount = keyedHash(src), int32(len(src))

	ann := map[string]string{}
	for k, v := range t.Annotations {
		if k != restartAnnotation {
			ann[k] = v
		}
	}
	r.Annotations = keyedHash(ann)
	if v := t.Annotations[restartAnnotation]; v != "" {
		if at, err := time.Parse(time.RFC3339, v); err == nil {
			r.RestartedAt = ts(metav1.NewTime(at))
		}
	}

	// The rest: a copy without what is hashed above or sent as it is (the main containers' images and resources, the
	// node selector and tolerations).
	o := *t.DeepCopy()
	o.Annotations = nil
	o.Spec.NodeSelector, o.Spec.Tolerations = nil, nil
	for i := range o.Spec.Containers {
		c := &o.Spec.Containers[i]
		c.Image, c.Resources, c.Env, c.EnvFrom = "", corev1.ResourceRequirements{}, nil, nil
	}
	for i := range o.Spec.InitContainers {
		o.Spec.InitContainers[i].Env, o.Spec.InitContainers[i].EnvFrom = nil, nil
	}
	for i := range o.Spec.Volumes {
		v := &o.Spec.Volumes[i]
		if v.ConfigMap != nil {
			v.ConfigMap.Name = ""
		}
		if v.Secret != nil {
			v.Secret.SecretName = ""
		}
		if p := v.Projected; p != nil {
			for j := range p.Sources {
				if p.Sources[j].ConfigMap != nil {
					p.Sources[j].ConfigMap.Name = ""
				}
				if p.Sources[j].Secret != nil {
					p.Sources[j].Secret.Name = ""
				}
			}
		}
	}
	r.Other = keyedHash(o)
	return r
}

// withRevision puts the revision of the whole template t on its slim copy, for the snapshot to read.
func withRevision(slim corev1.PodTemplateSpec, t corev1.PodTemplateSpec, generation int64) corev1.PodTemplateSpec {
	b, err := protojson.Marshal(templateRevision(t, generation))
	if err != nil {
		return slim
	}
	ann := make(map[string]string, len(slim.Annotations)+1)
	for k, v := range slim.Annotations {
		ann[k] = v
	}
	ann[revisionAnnotation] = string(b)
	slim.Annotations = ann
	return slim
}

// takeRevision reads the revision withRevision put on a slim template and returns the annotations without it.
func takeRevision(ann map[string]string) (*ikhnosv1.TemplateRevision, map[string]string) {
	raw, ok := ann[revisionAnnotation]
	if !ok {
		return nil, ann
	}
	out := make(map[string]string, len(ann))
	for k, v := range ann {
		if k != revisionAnnotation {
			out[k] = v
		}
	}
	r := &ikhnosv1.TemplateRevision{}
	if err := protojson.Unmarshal([]byte(raw), r); err != nil {
		return nil, out
	}
	return r, out
}
