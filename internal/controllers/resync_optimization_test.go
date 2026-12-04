package controllers

import (
	"testing"

	v1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/event"

	iammanagerv1alpha1 "github.com/keikoproj/iam-manager/api/v1alpha1"
	"github.com/keikoproj/iam-manager/internal/config"
)

func baseRole() *iammanagerv1alpha1.Iamrole {
	return &iammanagerv1alpha1.Iamrole{
		ObjectMeta: metav1.ObjectMeta{
			Generation: 3,
			Annotations: map[string]string{
				config.IRSAAnnotation:                     "sa-foo",
				config.IamManagerTagsAnnotation:           "k=v",
				config.IamManagerRoleNameSuffixAnnotation: "writer",
			},
		},
		Spec: iammanagerv1alpha1.IamroleSpec{
			PolicyDocument: iammanagerv1alpha1.PolicyDocument{
				Statement: []iammanagerv1alpha1.Statement{{
					Effect:   iammanagerv1alpha1.AllowPolicy,
					Action:   []string{"s3:GetObject"},
					Resource: []string{"arn:aws:s3:::bucket/*"},
				}},
			},
		},
	}
}

func mustHash(t *testing.T, role *iammanagerv1alpha1.Iamrole) string {
	t.Helper()
	h, err := computeReconcileHash(role)
	if err != nil {
		t.Fatalf("computeReconcileHash failed: %v", err)
	}
	if h == "" {
		t.Fatal("computeReconcileHash returned an empty hash")
	}
	return h
}

// TestComputeReconcileHash checks which CR changes move the hash. Spec and
// Iamrole-owned annotations must change it; other metadata must not.
func TestComputeReconcileHash(t *testing.T) {
	base := mustHash(t, baseRole())

	if again := mustHash(t, baseRole()); again != base {
		t.Fatalf("hash is not deterministic: %s != %s", again, base)
	}

	changes := []struct {
		name        string
		mutate      func(r *iammanagerv1alpha1.Iamrole)
		wantChanged bool
	}{
		{"policy action changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Spec.PolicyDocument.Statement[0].Action = []string{"s3:PutObject"}
		}, true},
		{"statement added", func(r *iammanagerv1alpha1.Iamrole) {
			r.Spec.PolicyDocument.Statement = append(r.Spec.PolicyDocument.Statement,
				iammanagerv1alpha1.Statement{Effect: iammanagerv1alpha1.AllowPolicy,
					Action: []string{"sqs:SendMessage"}, Resource: []string{"*"}})
		}, true},
		{"assume role policy set", func(r *iammanagerv1alpha1.Iamrole) {
			r.Spec.AssumeRolePolicyDocument = &iammanagerv1alpha1.AssumeRolePolicyDocument{Version: "2012-10-17"}
		}, true},
		{"role name set", func(r *iammanagerv1alpha1.Iamrole) { r.Spec.RoleName = "custom" }, true},
		{"IRSA annotation changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Annotations[config.IRSAAnnotation] = "sa-bar"
		}, true},
		{"IRSA annotation removed", func(r *iammanagerv1alpha1.Iamrole) {
			delete(r.Annotations, config.IRSAAnnotation)
		}, true},
		{"IRSA annotation set to empty value", func(r *iammanagerv1alpha1.Iamrole) {
			r.Annotations[config.IRSAAnnotation] = ""
		}, true},
		{"tags annotation changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Annotations[config.IamManagerTagsAnnotation] = "k=v2"
		}, true},
		{"additional-role annotation changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Annotations[config.IamManagerRoleNameSuffixAnnotation] = "reader"
		}, true},
		{"additional-role annotation removed", func(r *iammanagerv1alpha1.Iamrole) {
			delete(r.Annotations, config.IamManagerRoleNameSuffixAnnotation)
		}, true},
		{"unrelated annotation added", func(r *iammanagerv1alpha1.Iamrole) {
			r.Annotations["kubectl.kubernetes.io/last-applied-configuration"] = "{}"
		}, false},
		{"labels changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Labels = map[string]string{"team": "x"}
		}, false},
		{"generation and resourceVersion bumped", func(r *iammanagerv1alpha1.Iamrole) {
			r.Generation = 9
			r.ResourceVersion = "12345"
		}, false},
		{"status changed", func(r *iammanagerv1alpha1.Iamrole) {
			r.Status = iammanagerv1alpha1.IamroleStatus{State: iammanagerv1alpha1.Ready, RetryCount: 4}
		}, false},
	}

	for _, tc := range changes {
		t.Run(tc.name, func(t *testing.T) {
			role := baseRole()
			tc.mutate(role)
			changed := mustHash(t, role) != base
			if changed != tc.wantChanged {
				t.Fatalf("hash changed = %v, want %v", changed, tc.wantChanged)
			}
		})
	}
}

// TestComputeReconcileHash_AdditionalRoleAdded covers adding the
// additional-role annotation to a CR that did not have it. It does not bump
// metadata.generation, so only the hash can catch it.
func TestComputeReconcileHash_AdditionalRoleAdded(t *testing.T) {
	without := baseRole()
	delete(without.Annotations, config.IamManagerRoleNameSuffixAnnotation)
	with := baseRole()
	if mustHash(t, without) == mustHash(t, with) {
		t.Fatal("adding the additional-role annotation must change the hash")
	}
}

// TestComputeReconcileHash_NilAnnotations makes sure a CR without any
// annotations hashes without error and differs from one with owned annotations.
func TestComputeReconcileHash_NilAnnotations(t *testing.T) {
	role := baseRole()
	role.Annotations = nil
	if mustHash(t, role) == mustHash(t, baseRole()) {
		t.Fatal("CR without annotations must not hash the same as one with IRSA/tags annotations")
	}
}

// TestStatusUpdatePredicate_Update_ResourceVersionDrop covers Change 2: when
// the predicate flag is enabled, Update events with an unchanged
// ResourceVersion are dropped before they enter the workqueue. When the flag
// is off the existing behavior is preserved.
func TestStatusUpdatePredicate_Update_ResourceVersionDrop(t *testing.T) {
	// Each subtest sets Props for the duration of the test. We restore the
	// previous value via t.Cleanup so other tests in the package aren't
	// affected by leakage.
	tests := []struct {
		name        string
		flagEnabled bool
		oldRV       string
		newRV       string
		// statusEqual controls whether old/new have identical Status. When
		// they do, the existing predicate returns true; when they differ it
		// returns false. We use this to make sure the new RV-equal branch
		// fires *before* the status-equality check.
		statusEqual bool
		want        bool
	}{
		{
			name:        "flag off, RV equal, status equal — existing path returns true",
			flagEnabled: false,
			oldRV:       "100",
			newRV:       "100",
			statusEqual: true,
			want:        true,
		},
		{
			name:        "flag off, RV equal, status differs — existing path returns false",
			flagEnabled: false,
			oldRV:       "100",
			newRV:       "100",
			statusEqual: false,
			want:        false,
		},
		{
			name:        "flag on, RV equal — drop regardless of status",
			flagEnabled: true,
			oldRV:       "100",
			newRV:       "100",
			statusEqual: true,
			want:        false,
		},
		{
			name:        "flag on, RV equal, status differs — still drop (early return)",
			flagEnabled: true,
			oldRV:       "100",
			newRV:       "100",
			statusEqual: false,
			want:        false,
		},
		{
			name:        "flag on, RV differs, status equal — fall through to existing rule",
			flagEnabled: true,
			oldRV:       "100",
			newRV:       "101",
			statusEqual: true,
			want:        true,
		},
		{
			name:        "flag on, RV differs, status differs — existing rule returns false",
			flagEnabled: true,
			oldRV:       "100",
			newRV:       "101",
			statusEqual: false,
			want:        false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			withResyncPredicateFlag(t, tc.flagEnabled)

			oldStatus := iammanagerv1alpha1.IamroleStatus{State: iammanagerv1alpha1.Ready, RoleName: "role1"}
			newStatus := oldStatus
			if !tc.statusEqual {
				newStatus.RetryCount = oldStatus.RetryCount + 1
			}

			oldObj := &iammanagerv1alpha1.Iamrole{
				ObjectMeta: metav1.ObjectMeta{ResourceVersion: tc.oldRV},
				Status:     oldStatus,
			}
			newObj := &iammanagerv1alpha1.Iamrole{
				ObjectMeta: metav1.ObjectMeta{ResourceVersion: tc.newRV},
				Status:     newStatus,
			}

			got := StatusUpdatePredicate{}.Update(event.UpdateEvent{ObjectOld: oldObj, ObjectNew: newObj})
			if got != tc.want {
				t.Fatalf("StatusUpdatePredicate.Update() = %v, want %v", got, tc.want)
			}
		})
	}
}

// withResyncPredicateFlag swaps config.Props for one whose
// IsResyncPredicateEnabled() returns `enabled`. We have to mutate the global
// because the predicate reads it directly; the t.Cleanup hook restores the
// previous value so tests can run in any order. The configmap below is the
// minimum that satisfies LoadProperties without it reaching out to AWS STS
// or EKS (both gated on empty aws.accountId / IRSA enabled).
func withResyncPredicateFlag(t *testing.T, enabled bool) {
	t.Helper()
	prev := config.Props
	t.Cleanup(func() { config.Props = prev })

	cm := &v1.ConfigMap{
		Data: map[string]string{
			"aws.accountId":                       "123456789012",
			"controller.resync.predicate.enabled": boolStr(enabled),
		},
	}
	if err := config.LoadProperties("", cm); err != nil {
		t.Fatalf("LoadProperties failed: %v", err)
	}
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
