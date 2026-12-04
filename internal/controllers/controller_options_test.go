/*

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package controllers

import (
	"testing"

	v1 "k8s.io/api/core/v1"

	"github.com/keikoproj/iam-manager/internal/config"
)

// TestIamroleControllerOptions_PriorityQueue checks that UsePriorityQueue is
// always set explicitly and follows controller.priorityqueue.enabled.
func TestIamroleControllerOptions_PriorityQueue(t *testing.T) {
	tests := []struct {
		name string
		data map[string]string
		want bool
	}{
		{name: "flag absent", data: map[string]string{}, want: true},
		{name: "flag true", data: map[string]string{"controller.priorityqueue.enabled": "true"}, want: true},
		{name: "flag false", data: map[string]string{"controller.priorityqueue.enabled": "false"}, want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			prev := config.Props
			t.Cleanup(func() { config.Props = prev })

			// aws.accountId keeps LoadProperties from calling STS.
			tc.data["aws.accountId"] = "123456789012"
			if err := config.LoadProperties("", &v1.ConfigMap{Data: tc.data}); err != nil {
				t.Fatalf("LoadProperties failed: %v", err)
			}

			opts := iamroleControllerOptions()
			if opts.UsePriorityQueue == nil {
				t.Fatal("UsePriorityQueue must be set explicitly, got nil")
			}
			if *opts.UsePriorityQueue != tc.want {
				t.Fatalf("UsePriorityQueue = %v, want %v", *opts.UsePriorityQueue, tc.want)
			}
			if opts.MaxConcurrentReconciles != config.DefaultMaxConcurrentReconciles {
				t.Fatalf("MaxConcurrentReconciles = %d, want %d",
					opts.MaxConcurrentReconciles, config.DefaultMaxConcurrentReconciles)
			}
		})
	}
}
