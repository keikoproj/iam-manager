package awsapi

import (
	"context"
	"encoding/json"
	"net/url"
	"reflect"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/iam"
	"github.com/keikoproj/iam-manager/pkg/logging"
)

// syncExistingRole brings a role that already existed in AWS in line with req. It compares
// each setting with what AWS already has and calls the matching write API only when they
// differ, so a reconcile of an unchanged role makes read calls only.
func (i *IAM) syncExistingRole(ctx context.Context, req IAMRoleRequest, role *iam.Role, tags []*iam.Tag) error {
	log := logging.Logger(ctx, "awsapi", "iam", "syncExistingRole")
	log = log.WithValues("roleName", req.Name)

	if tagsUpToDate(tags, req.Tags) {
		log.V(1).Info("Tags are up to date, skipping TagRole")
	} else if _, err := i.TagRole(ctx, req); err != nil {
		return err
	}

	// An empty boundary in the request still goes through AddPermissionBoundary so its input
	// validation keeps rejecting it.
	if req.ManagedPermissionBoundaryPolicy != "" && permissionBoundaryArn(role) == req.ManagedPermissionBoundaryPolicy {
		log.V(1).Info("Permission boundary is up to date, skipping PutRolePermissionsBoundary")
	} else if err := i.AddPermissionBoundary(ctx, req); err != nil {
		return err
	}

	if err := i.attachMissingManagedPolicies(ctx, req); err != nil {
		return err
	}

	return i.syncRoleSettings(ctx, req, role)
}

// syncRoleSettings updates the description, session duration, trust policy and inline
// policy of an existing role, skipping each write whose value already matches AWS.
func (i *IAM) syncRoleSettings(ctx context.Context, req IAMRoleRequest, role *iam.Role) error {
	log := logging.Logger(ctx, "awsapi", "iam", "syncRoleSettings")
	log = log.WithValues("roleName", req.Name)

	if aws.StringValue(role.Description) == req.Description &&
		aws.Int64Value(role.MaxSessionDuration) == req.SessionDuration {
		log.V(1).Info("Description and session duration are up to date, skipping UpdateRole")
	} else if err := i.updateRoleSettings(ctx, req); err != nil {
		return err
	}

	if policyDocumentsEqual(aws.StringValue(role.AssumeRolePolicyDocument), req.TrustPolicy) {
		log.V(1).Info("Trust policy is up to date, skipping UpdateAssumeRolePolicy")
	} else if err := i.updateAssumeRolePolicy(ctx, req); err != nil {
		return err
	}

	existingPolicy := i.getExistingInlinePolicy(ctx, req)

	if i.DisallowSameAccountDynamoDBAccess {
		accountID, err := ExtractRoleAwsAccount(ctx, &iam.GetRoleOutput{Role: role})
		if err != nil {
			return err
		}
		if err := validateSameAccountDynamoDBAccess(ctx, req, accountID, existingPolicy); err != nil {
			return err
		}
	}

	if existingPolicy != nil && policyDocumentsEqual(*existingPolicy, req.PermissionPolicy) {
		log.V(1).Info("Inline policy is up to date, skipping PutRolePolicy")
		return nil
	}
	_, err := i.AttachInlineRolePolicy(ctx, req)
	return err
}

// attachMissingManagedPolicies attaches the managed policies in req that are not attached
// to the role yet. If the attached policies cannot be listed, it attaches all of them.
func (i *IAM) attachMissingManagedPolicies(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "attachMissingManagedPolicies")
	log = log.WithValues("roleName", req.Name)

	attached, err := i.listAttachedPolicyArns(req.Name)
	if err != nil {
		log.Info("Unable to list attached managed policies, attaching all of them", "error", err.Error())
		attached = map[string]bool{}
	}

	for _, policy := range req.ManagedPolicies {
		if policy == "" {
			continue
		}
		if attached[policy] {
			log.V(1).Info("Managed policy is already attached, skipping AttachRolePolicy", "policy", policy)
			continue
		}
		if err := i.AttachManagedRolePolicy(ctx, policy, req.Name); err != nil {
			log.Error(err, "Error while attaching managed policy", "policy", policy)
			return err
		}
		attached[policy] = true
	}
	return nil
}

// listAttachedPolicyArns returns the ARNs of the managed policies attached to a role.
func (i *IAM) listAttachedPolicyArns(roleName string) (map[string]bool, error) {
	arns := map[string]bool{}
	input := &iam.ListAttachedRolePoliciesInput{RoleName: aws.String(roleName)}
	for {
		out, err := i.Client.ListAttachedRolePolicies(input)
		if err != nil {
			return nil, err
		}
		for _, p := range out.AttachedPolicies {
			arns[aws.StringValue(p.PolicyArn)] = true
		}
		if !aws.BoolValue(out.IsTruncated) || aws.StringValue(out.Marker) == "" {
			return arns, nil
		}
		input.Marker = out.Marker
	}
}

// getExistingInlinePolicy returns the decoded document of the role's inline policy, or nil
// if it does not exist or cannot be read. A nil result makes the caller write the policy.
func (i *IAM) getExistingInlinePolicy(ctx context.Context, req IAMRoleRequest) *string {
	log := logging.Logger(ctx, "awsapi", "iam", "getExistingInlinePolicy")
	log = log.WithValues("roleName", req.Name)

	out, err := i.Client.GetRolePolicy(&iam.GetRolePolicyInput{
		PolicyName: aws.String(req.PolicyName),
		RoleName:   aws.String(req.Name),
	})
	if err != nil {
		if aerr, ok := err.(awserr.Error); !ok || aerr.Code() != iam.ErrCodeNoSuchEntityException {
			log.Info("Unable to get the inline policy, it will be written", "error", err.Error())
		}
		return nil
	}

	doc, err := url.QueryUnescape(aws.StringValue(out.PolicyDocument))
	if err != nil {
		log.Info("Unable to decode the inline policy, it will be written", "error", err.Error())
		return nil
	}
	return &doc
}

// tagsUpToDate reports whether every tag in want is already on the role with the same value.
func tagsUpToDate(existing []*iam.Tag, want map[string]string) bool {
	have := make(map[string]string, len(existing))
	for _, t := range existing {
		have[aws.StringValue(t.Key)] = aws.StringValue(t.Value)
	}
	for k, v := range want {
		if got, ok := have[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func permissionBoundaryArn(role *iam.Role) string {
	if role.PermissionsBoundary == nil {
		return ""
	}
	return aws.StringValue(role.PermissionsBoundary.PermissionsBoundaryArn)
}

// policyDocumentsEqual compares a policy document returned by AWS, which is URL-encoded,
// with the requested one. Documents are compared as JSON so formatting and key order do not
// matter. If either document is not valid JSON, they are compared as plain strings.
func policyDocumentsEqual(awsDoc, wantDoc string) bool {
	decoded, err := url.QueryUnescape(awsDoc)
	if err != nil {
		return false
	}
	if decoded == wantDoc {
		return true
	}

	var have, want interface{}
	if err := json.Unmarshal([]byte(decoded), &have); err != nil {
		return false
	}
	if err := json.Unmarshal([]byte(wantDoc), &want); err != nil {
		return false
	}
	return reflect.DeepEqual(have, want)
}
