/*
Copyright 2026 The Fluid Authors.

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

package base

import (
	"context"
	"testing"

	"github.com/golang/mock/gomock"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrlclient "sigs.k8s.io/controller-runtime/pkg/client"
	ctrlfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"

	datav1alpha1 "github.com/fluid-cloudnative/fluid/api/v1alpha1"
	"github.com/fluid-cloudnative/fluid/pkg/common"
	"github.com/fluid-cloudnative/fluid/pkg/dataoperation"
	opmock "github.com/fluid-cloudnative/fluid/pkg/dataoperation/mock"
)

// processTTL must not panic when deleting an expired data operation fails.
// A development logger panics on a logr call with an odd number of key/value args.
func TestProcessTTLDeleteFailure(t *testing.T) {
	ctrl := gomock.NewController(t)
	operation := opmock.NewMockOperationInterface(ctrl)
	dataLoad := &datav1alpha1.DataLoad{ObjectMeta: metav1.ObjectMeta{Name: "test", Namespace: "default"}}
	operation.EXPECT().GetTTL().Return(new(int32), nil)
	operation.EXPECT().GetOperationObject().Return(dataLoad)
	operation.EXPECT().GetOperationType().Return(dataoperation.DataLoadType).AnyTimes()

	client := interceptor.NewClient(ctrlfake.NewClientBuilder().Build(), interceptor.Funcs{
		Delete: func(ctx context.Context, c ctrlclient.WithWatch, obj ctrlclient.Object, opts ...ctrlclient.DeleteOption) error {
			return apierrors.NewForbidden(schema.GroupResource{Resource: "dataloads"}, "test", nil)
		},
	})
	opStatus := &datav1alpha1.OperationStatus{
		Conditions: []datav1alpha1.Condition{{
			Type:               common.Complete,
			LastTransitionTime: metav1.Now(),
		}},
	}

	defer func() {
		if r := recover(); r != nil {
			t.Fatalf("processTTL panicked: %v", r)
		}
	}()
	_, err := processTTL(opStatus, operation, zap.New(zap.UseDevMode(true)), client)
	if !apierrors.IsForbidden(err) {
		t.Errorf("expected the forbidden delete error, got %v", err)
	}
}
