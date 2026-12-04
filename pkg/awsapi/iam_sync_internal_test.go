package awsapi

import (
	"net/url"
	"testing"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/service/iam"
)

func TestPolicyDocumentsEqual(t *testing.T) {
	doc := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":"s3:GetObject","Resource":"*"}]}`
	reordered := `{ "Statement": [ { "Resource": "*", "Action": "s3:GetObject", "Effect": "Allow" } ], "Version": "2012-10-17" }`
	changed := `{"Version":"2012-10-17","Statement":[{"Effect":"Deny","Action":"s3:GetObject","Resource":"*"}]}`

	cases := []struct {
		name   string
		awsDoc string
		want   string
		equal  bool
	}{
		{"identical, url-encoded", url.QueryEscape(doc), doc, true},
		{"identical, not encoded", doc, doc, true},
		{"reordered keys and whitespace", url.QueryEscape(reordered), doc, true},
		{"different effect", url.QueryEscape(changed), doc, false},
		{"empty aws document", "", doc, false},
		{"invalid json, same string", "not-json", "not-json", true},
		{"invalid json, different string", "not-json", "other", false},
		{"bad url encoding", "%zz", doc, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := policyDocumentsEqual(tc.awsDoc, tc.want); got != tc.equal {
				t.Fatalf("policyDocumentsEqual() = %v, want %v", got, tc.equal)
			}
		})
	}
}

func TestTagsUpToDate(t *testing.T) {
	tag := func(k, v string) *iam.Tag { return &iam.Tag{Key: aws.String(k), Value: aws.String(v)} }
	existing := []*iam.Tag{tag("managedBy", "iam-manager"), tag("Namespace", "ns"), tag("extra", "x")}

	cases := []struct {
		name string
		want map[string]string
		ok   bool
	}{
		{"subset present", map[string]string{"managedBy": "iam-manager", "Namespace": "ns"}, true},
		{"nothing wanted", nil, true},
		{"value differs", map[string]string{"Namespace": "other"}, false},
		{"key missing", map[string]string{"Cluster": "c1"}, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tagsUpToDate(existing, tc.want); got != tc.ok {
				t.Fatalf("tagsUpToDate() = %v, want %v", got, tc.ok)
			}
		})
	}
}

func TestPermissionBoundaryArn(t *testing.T) {
	if got := permissionBoundaryArn(&iam.Role{}); got != "" {
		t.Fatalf("expected empty boundary, got %q", got)
	}
	arn := "arn:aws:iam::123456789012:policy/boundary"
	role := &iam.Role{PermissionsBoundary: &iam.AttachedPermissionsBoundary{PermissionsBoundaryArn: aws.String(arn)}}
	if got := permissionBoundaryArn(role); got != arn {
		t.Fatalf("expected %q, got %q", arn, got)
	}
}
