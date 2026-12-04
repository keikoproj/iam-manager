package awsapi_test

import (
	"errors"
	"net/url"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/service/iam"
	"github.com/keikoproj/iam-manager/internal/config"
	"github.com/keikoproj/iam-manager/pkg/awsapi"
	"go.uber.org/mock/gomock"
	"gopkg.in/check.v1"
)

const (
	syncRoleName   = "EXISTING_ROLE"
	syncPolicyName = "custom"
	syncRoleArn    = "arn:aws:iam::123456789012:role/EXISTING_ROLE"
	syncTrust      = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"ec2.amazonaws.com"},"Action":"sts:AssumeRole"}]}`
	syncInline     = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["s3:GetObject"],"Resource":"*"}]}`
	syncOtherDoc   = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["sqs:SendMessage"],"Resource":"*"}]}`
	syncDynamoDoc  = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Action":["dynamodb:GetItem"],"Resource":"arn:aws:dynamodb:us-west-2:123456789012:table/t"}]}`
	syncExtraArn   = "arn:aws:iam::123456789012:policy/EXTRA"
	syncSessionDur = int64(3600)
	syncDesc       = "managed by iam-manager"
)

// The same trust policy as syncTrust, reformatted with different key order and whitespace,
// the way AWS might return it.
const syncTrustReformatted = `{
  "Statement": [{"Action": "sts:AssumeRole", "Principal": {"Service": "ec2.amazonaws.com"}, "Effect": "Allow"}],
  "Version": "2012-10-17"
}`

func syncRequest() awsapi.IAMRoleRequest {
	return awsapi.IAMRoleRequest{
		Name:                            syncRoleName,
		PolicyName:                      syncPolicyName,
		Description:                     syncDesc,
		SessionDuration:                 syncSessionDur,
		TrustPolicy:                     syncTrust,
		PermissionPolicy:                syncInline,
		ManagedPermissionBoundaryPolicy: config.Props.ManagedPermissionBoundaryPolicy(),
		ManagedPolicies:                 []string{config.Props.ManagedPolicies()[0]},
		Tags:                            map[string]string{"managedBy": "iam-manager"},
	}
}

// upToDateRole returns the role as AWS would report it when it already matches syncRequest().
func upToDateRole() *iam.Role {
	return &iam.Role{
		RoleId:                   aws.String("ABCDE1234"),
		RoleName:                 aws.String(syncRoleName),
		Arn:                      aws.String(syncRoleArn),
		Description:              aws.String(syncDesc),
		MaxSessionDuration:       aws.Int64(syncSessionDur),
		AssumeRolePolicyDocument: aws.String(url.QueryEscape(syncTrustReformatted)),
		PermissionsBoundary: &iam.AttachedPermissionsBoundary{
			PermissionsBoundaryArn: aws.String(config.Props.ManagedPermissionBoundaryPolicy()),
		},
	}
}

func (s *IAMAPISuite) expectRoleReads(role *iam.Role, tags []*iam.Tag) {
	s.mockI.EXPECT().GetRole(&iam.GetRoleInput{RoleName: aws.String(syncRoleName)}).Times(1).Return(&iam.GetRoleOutput{Role: role}, nil)
	s.mockI.EXPECT().ListRoleTags(&iam.ListRoleTagsInput{RoleName: aws.String(syncRoleName)}).Times(1).Return(&iam.ListRoleTagsOutput{Tags: tags}, nil)
}

func (s *IAMAPISuite) expectAttached(arns ...string) {
	var attached []*iam.AttachedPolicy
	for _, a := range arns {
		attached = append(attached, &iam.AttachedPolicy{PolicyArn: aws.String(a)})
	}
	s.mockI.EXPECT().ListAttachedRolePolicies(&iam.ListAttachedRolePoliciesInput{RoleName: aws.String(syncRoleName)}).Times(1).Return(&iam.ListAttachedRolePoliciesOutput{AttachedPolicies: attached}, nil)
}

func (s *IAMAPISuite) expectInlinePolicy(doc string) {
	s.mockI.EXPECT().GetRolePolicy(&iam.GetRolePolicyInput{PolicyName: aws.String(syncPolicyName), RoleName: aws.String(syncRoleName)}).Times(1).Return(&iam.GetRolePolicyOutput{PolicyDocument: aws.String(url.QueryEscape(doc))}, nil)
}

func managedByTag() []*iam.Tag {
	return []*iam.Tag{{Key: aws.String("managedBy"), Value: aws.String("iam-manager")}}
}

// An existing role that already matches the request gets read calls only. gomock fails the
// test on any write call because none is expected.
func (s *IAMAPISuite) TestEnsureRoleExistingUpToDateSkipsAllWrites(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.expectAttached(config.Props.ManagedPolicies()[0])
	s.expectInlinePolicy(syncInline)

	resp, err := s.mockIAM.EnsureRole(s.ctx, syncRequest())
	c.Assert(err, check.IsNil)
	c.Assert(resp.RoleARN, check.Equals, syncRoleArn)
	c.Assert(resp.RoleID, check.Equals, "ABCDE1234")
}

// Every setting differs, so every write API is called, and only the missing managed policy
// is attached.
func (s *IAMAPISuite) TestEnsureRoleExistingOutOfDateWritesChanges(c *check.C) {
	role := upToDateRole()
	role.Description = aws.String("old description")
	role.AssumeRolePolicyDocument = aws.String(url.QueryEscape(syncOtherDoc))
	role.PermissionsBoundary = nil
	s.expectRoleReads(role, []*iam.Tag{{Key: aws.String("managedBy"), Value: aws.String("someone-else")}})
	s.expectAttached(syncExtraArn)
	s.expectInlinePolicy(syncOtherDoc)

	req := syncRequest()
	s.mockI.EXPECT().TagRole(&iam.TagRoleInput{RoleName: aws.String(syncRoleName), Tags: managedByTag()}).Times(1).Return(&iam.TagRoleOutput{}, nil)
	s.mockI.EXPECT().PutRolePermissionsBoundary(&iam.PutRolePermissionsBoundaryInput{RoleName: aws.String(syncRoleName), PermissionsBoundary: aws.String(req.ManagedPermissionBoundaryPolicy)}).Times(1).Return(&iam.PutRolePermissionsBoundaryOutput{}, nil)
	s.mockI.EXPECT().AttachRolePolicy(&iam.AttachRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyArn: aws.String(req.ManagedPolicies[0])}).Times(1).Return(&iam.AttachRolePolicyOutput{}, nil)
	s.mockI.EXPECT().UpdateRole(&iam.UpdateRoleInput{RoleName: aws.String(syncRoleName), MaxSessionDuration: aws.Int64(syncSessionDur), Description: aws.String(syncDesc)}).Times(1).Return(&iam.UpdateRoleOutput{}, nil)
	s.mockI.EXPECT().UpdateAssumeRolePolicy(&iam.UpdateAssumeRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyDocument: aws.String(syncTrust)}).Times(1).Return(&iam.UpdateAssumeRolePolicyOutput{}, nil)
	s.mockI.EXPECT().PutRolePolicy(&iam.PutRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyName: aws.String(syncPolicyName), PolicyDocument: aws.String(syncInline)}).Times(1).Return(&iam.PutRolePolicyOutput{}, nil)

	_, err := s.mockIAM.EnsureRole(s.ctx, req)
	c.Assert(err, check.IsNil)
}

// Only the inline policy changed, so PutRolePolicy is the only write.
func (s *IAMAPISuite) TestEnsureRoleExistingInlinePolicyChangeOnly(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.expectAttached(config.Props.ManagedPolicies()[0])
	s.expectInlinePolicy(syncInline)

	req := syncRequest()
	req.PermissionPolicy = syncOtherDoc
	s.mockI.EXPECT().PutRolePolicy(&iam.PutRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyName: aws.String(syncPolicyName), PolicyDocument: aws.String(syncOtherDoc)}).Times(1).Return(&iam.PutRolePolicyOutput{}, nil)

	_, err := s.mockIAM.EnsureRole(s.ctx, req)
	c.Assert(err, check.IsNil)
}

// A role without the inline policy yet gets it written.
func (s *IAMAPISuite) TestEnsureRoleExistingMissingInlinePolicy(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.expectAttached(config.Props.ManagedPolicies()[0])
	s.mockI.EXPECT().GetRolePolicy(gomock.Any()).Times(1).Return(nil, awserr.New(iam.ErrCodeNoSuchEntityException, "", errors.New(iam.ErrCodeNoSuchEntityException)))
	s.mockI.EXPECT().PutRolePolicy(&iam.PutRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyName: aws.String(syncPolicyName), PolicyDocument: aws.String(syncInline)}).Times(1).Return(&iam.PutRolePolicyOutput{}, nil)

	_, err := s.mockIAM.EnsureRole(s.ctx, syncRequest())
	c.Assert(err, check.IsNil)
}

// If the attached managed policies cannot be listed, all requested ones are attached.
func (s *IAMAPISuite) TestEnsureRoleExistingListAttachedFailsAttachesAll(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.mockI.EXPECT().ListAttachedRolePolicies(gomock.Any()).Times(1).Return(nil, awserr.New(iam.ErrCodeServiceFailureException, "", errors.New(iam.ErrCodeServiceFailureException)))
	s.mockI.EXPECT().AttachRolePolicy(&iam.AttachRolePolicyInput{RoleName: aws.String(syncRoleName), PolicyArn: aws.String(config.Props.ManagedPolicies()[0])}).Times(1).Return(&iam.AttachRolePolicyOutput{}, nil)
	s.expectInlinePolicy(syncInline)

	_, err := s.mockIAM.EnsureRole(s.ctx, syncRequest())
	c.Assert(err, check.IsNil)
}

// Attached managed policies are read across all pages.
func (s *IAMAPISuite) TestEnsureRoleExistingListAttachedPaginates(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.mockI.EXPECT().ListAttachedRolePolicies(&iam.ListAttachedRolePoliciesInput{RoleName: aws.String(syncRoleName)}).Times(1).Return(&iam.ListAttachedRolePoliciesOutput{
		AttachedPolicies: []*iam.AttachedPolicy{{PolicyArn: aws.String(syncExtraArn)}},
		IsTruncated:      aws.Bool(true),
		Marker:           aws.String("page2"),
	}, nil)
	s.mockI.EXPECT().ListAttachedRolePolicies(&iam.ListAttachedRolePoliciesInput{RoleName: aws.String(syncRoleName), Marker: aws.String("page2")}).Times(1).Return(&iam.ListAttachedRolePoliciesOutput{
		AttachedPolicies: []*iam.AttachedPolicy{{PolicyArn: aws.String(config.Props.ManagedPolicies()[0])}},
		IsTruncated:      aws.Bool(false),
	}, nil)
	s.expectInlinePolicy(syncInline)

	_, err := s.mockIAM.EnsureRole(s.ctx, syncRequest())
	c.Assert(err, check.IsNil)
}

// The same-account DynamoDB check still applies on the existing-role path, using the role
// that was already read instead of a second GetRole call.
func (s *IAMAPISuite) TestEnsureRoleExistingRejectsNewSameAccountDynamoDBAccess(c *check.C) {
	s.expectRoleReads(upToDateRole(), managedByTag())
	s.expectAttached(config.Props.ManagedPolicies()[0])
	s.expectInlinePolicy(syncInline)

	req := syncRequest()
	req.PermissionPolicy = syncDynamoDoc
	_, err := s.mockIAM.EnsureRole(s.ctx, req)
	c.Assert(err, check.NotNil)
	c.Assert(err.Error(), check.Matches, ".*DynamoDB access to the same AWS account.*")
}

// An error from a write API is returned.
func (s *IAMAPISuite) TestEnsureRoleExistingTrustPolicyWriteFails(c *check.C) {
	role := upToDateRole()
	role.AssumeRolePolicyDocument = aws.String(url.QueryEscape(syncOtherDoc))
	s.expectRoleReads(role, managedByTag())
	s.expectAttached(config.Props.ManagedPolicies()[0])
	s.mockI.EXPECT().UpdateAssumeRolePolicy(gomock.Any()).Times(1).Return(nil, awserr.New(iam.ErrCodeLimitExceededException, "", errors.New(iam.ErrCodeLimitExceededException)))

	_, err := s.mockIAM.EnsureRole(s.ctx, syncRequest())
	c.Assert(err, check.NotNil)
}
