package awsapi

//go:generate mockgen -destination=mocks/mock_iamiface.go -package=mock_awsapi github.com/aws/aws-sdk-go/service/iam/iamiface IAMAPI

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go/aws"
	"github.com/aws/aws-sdk-go/aws/awserr"
	"github.com/aws/aws-sdk-go/aws/client"
	"github.com/aws/aws-sdk-go/aws/request"
	"github.com/aws/aws-sdk-go/aws/session"
	"github.com/aws/aws-sdk-go/service/iam"
	"github.com/aws/aws-sdk-go/service/iam/iamiface"
	"github.com/keikoproj/iam-manager/pkg/logging"
)

// IAMIface defines interface methods
type IAMIface interface {
	CreateRole(ctx context.Context, req IAMRoleRequest)
	EnsureRole(ctx context.Context, req IAMRoleRequest)
	UpdateRole(ctx context.Context, req IAMRoleRequest)
	DeleteRole(ctx context.Context, roleName string)
	GetRole(ctx context.Context, roleName string)
	AttachInlineRolePolicy(ctx context.Context, req IAMRoleRequest)
	AddPermissionBoundary(ctx context.Context, req IAMRoleRequest) error
	GetRolePolicy(ctx context.Context, req IAMRoleRequest) bool
}

const (
	RoleExistsAlreadyForOtherNamespace = "Please choose a different name"
)

// IAMRoleRequest struct
type IAMRoleRequest struct {
	Name                            string
	PolicyName                      string
	Description                     string
	SessionDuration                 int64
	TrustPolicy                     string
	PermissionPolicy                string
	ManagedPermissionBoundaryPolicy string
	ManagedPolicies                 []string
	Tags                            map[string]string
}

type IAMRoleResponse struct {
	RoleARN string
	RoleID  string
}

func NewIAMRoleResponseFromGetRole(output iam.GetRoleOutput) *IAMRoleResponse {
	return &IAMRoleResponse{
		RoleARN: aws.StringValue(output.Role.Arn),
		RoleID:  aws.StringValue(output.Role.RoleId),
	}
}

func NewIAMRoleResponseFromCreateRole(output iam.CreateRoleOutput) *IAMRoleResponse {
	return &IAMRoleResponse{
		RoleARN: aws.StringValue(output.Role.Arn),
		RoleID:  aws.StringValue(output.Role.RoleId),
	}
}

type IAM struct {
	Client                            iamiface.IAMAPI
	DisallowSameAccountDynamoDBAccess bool
}

func NewIAM(region string, disallowSameAccountDynamoDBAccess bool) *IAM {
	config := aws.NewConfig().
		WithRegion(region).
		WithCredentialsChainVerboseErrors(true)

	// Setup retryer
	request.WithRetryer(config, client.DefaultRetryer{
		NumMaxRetries:    12,
		MinThrottleDelay: time.Second * 5,
		MaxThrottleDelay: time.Second * 60,
		MinRetryDelay:    time.Second * 1,
		MaxRetryDelay:    time.Second * 5,
	})

	sess, err := session.NewSession(config)
	if err != nil {
		panic(err)
	}
	return &IAM{
		Client:                            iam.New(sess),
		DisallowSameAccountDynamoDBAccess: disallowSameAccountDynamoDBAccess,
	}
}

// EnsureRole ensures that a role exists, and that it has the appropriate configuration.
// For a role that already exists, it compares each setting with AWS and only calls the
// write APIs for settings that differ.
func (i *IAM) EnsureRole(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "EnsureRole")
	log = log.WithValues("roleName", req.Name)

	// Get the role, or create it.
	log.V(1).Info("Verifying that IAM Role exists")
	role, existing, err := i.getOrCreateRole(ctx, req)
	if err != nil {
		return &IAMRoleResponse{}, err
	}

	//Verify tags
	log.V(1).Info("Verifying Tags")
	tags, err := i.verifyTags(ctx, req)
	if err != nil {
		return &IAMRoleResponse{}, err
	}

	if existing != nil {
		if err := i.syncExistingRole(ctx, req, existing, tags); err != nil {
			log.Error(err, "Error while updating role")
			return &IAMRoleResponse{}, err
		}
		return role, nil
	}

	// The role was just created: write every setting.
	if err := i.configureNewRole(ctx, req); err != nil {
		return &IAMRoleResponse{}, err
	}
	return role, nil
}

// configureNewRole writes the tags, permission boundary, managed policies and inline policy
// of a role that was just created.
func (i *IAM) configureNewRole(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "configureNewRole")
	log = log.WithValues("roleName", req.Name)

	//Attach a tag
	log.V(1).Info("Attaching Tag")
	if _, err := i.TagRole(ctx, req); err != nil {
		return err
	}

	//Add permission boundary
	log.V(1).Info("Attaching Permission Boundary")
	if err := i.AddPermissionBoundary(ctx, req); err != nil {
		return err
	}

	//Attach managed role policy
	log.V(1).Info("Attaching Managed policies")
	for _, policy := range req.ManagedPolicies {
		if policy != "" {
			if err := i.AttachManagedRolePolicy(ctx, policy, req.Name); err != nil {
				log.Error(err, "Error while attaching managed policy", "policy", policy)
				return err
			}
		}
	}

	log.V(1).Info("Attaching Inline role policies")
	if _, err := i.UpdateRole(ctx, req); err != nil {
		log.Error(err, "Error while updating role")
		return err
	}
	return nil
}

// GetOrCreateRole will try to create a new IAM Role in AWS. If it exists already, it will
// use that role. In either case we return back an IAMRoleResponse{} object.
func (i *IAM) GetOrCreateRole(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	resp, _, err := i.getOrCreateRole(ctx, req)
	return resp, err
}

// getOrCreateRole works like GetOrCreateRole and also returns the role as AWS reported it
// when the role already existed. The returned *iam.Role is nil when the role was just created.
func (i *IAM) getOrCreateRole(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, *iam.Role, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "GetOrCreateRole")
	log = log.WithValues("roleName", req.Name)

	// Try getting the role. If the role already exists, just return it.
	getResp, err := i.GetRole(ctx, req)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.Info("Role does not already exist")
			default:
				return nil, nil, err
			}
		}
	}
	if getResp != nil && getResp.Role != nil {
		return NewIAMRoleResponseFromGetRole(*getResp), getResp.Role, nil
	}

	// If the role already exists - we'll figure that out based on the error that is returned by AWS.
	createResp, err := i.CreateRole(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	if createResp != nil {
		return NewIAMRoleResponseFromCreateRole(*createResp), nil, nil
	}

	// if we got here, something really strange happened.. we got no errors, but also no responses?
	return nil, nil, nil
}

// VerifyTags function verifies the tags attached to the role
func (i *IAM) VerifyTags(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	if _, err := i.verifyTags(ctx, req); err != nil {
		return nil, err
	}
	return &IAMRoleResponse{}, nil
}

// verifyTags works like VerifyTags and also returns the tags that are on the role.
func (i *IAM) verifyTags(ctx context.Context, req IAMRoleRequest) ([]*iam.Tag, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "VerifyTags")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")

	//Lets first list the tags and look for namespace and cluster tags
	listTags, err := i.Client.ListRoleTags(&iam.ListRoleTagsInput{
		RoleName: aws.String(req.Name),
	})

	if err != nil {
		return nil, err
	}

	flag := false
	for _, tag := range listTags.Tags {
		if aws.StringValue(tag.Key) == "Namespace" {
			if aws.StringValue(tag.Value) != req.Tags["Namespace"] {
				flag = true
				break
			}
		}
		if aws.StringValue(tag.Key) == "Cluster" {
			if aws.StringValue(tag.Value) != req.Tags["Cluster"] {
				flag = true
				break
			}
		}
	}

	if flag {
		return nil, fmt.Errorf("role name %s in AWS is not available. %s", req.Name, RoleExistsAlreadyForOtherNamespace)
	}

	return listTags.Tags, nil
}

// TagRole tags role with appropriate tags
func (i *IAM) TagRole(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "TagRole")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")

	//Attach the tags
	var tags []*iam.Tag
	for k, v := range req.Tags {
		tag := &iam.Tag{
			Key:   aws.String(k),
			Value: aws.String(v),
		}
		tags = append(tags, tag)
	}
	input := &iam.TagRoleInput{
		RoleName: aws.String(req.Name),
		Tags:     tags,
	}

	_, err := i.Client.TagRole(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeInvalidInputException:
				log.Error(err, iam.ErrCodeInvalidInputException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())

		}
		return &IAMRoleResponse{}, err
	}

	log.V(1).Info("Successfully completed TagRole call")
	return &IAMRoleResponse{}, nil
}

// AddPermissionBoundary adds permission boundary to the existing roles
func (i *IAM) AddPermissionBoundary(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "AddPermissionBoundary")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")
	input := &iam.PutRolePermissionsBoundaryInput{
		RoleName:            aws.String(req.Name),
		PermissionsBoundary: aws.String(req.ManagedPermissionBoundaryPolicy),
	}

	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		return err
	}

	_, err := i.Client.PutRolePermissionsBoundary(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeInvalidInputException:
				log.Error(err, iam.ErrCodeInvalidInputException)
			case iam.ErrCodeUnmodifiableEntityException:
				log.Error(err, iam.ErrCodeUnmodifiableEntityException)
			case iam.ErrCodePolicyNotAttachableException:
				log.Error(err, iam.ErrCodePolicyNotAttachableException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())
		}
		return err
	}

	log.V(1).Info("successfully added permission boundary")
	return nil
}

// UpdateRole updates role
func (i *IAM) UpdateRole(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "UpdateRole")
	log = log.WithValues("roleName", req.Name)

	if err := i.updateRoleSettings(ctx, req); err != nil {
		return nil, err
	}
	if err := i.updateAssumeRolePolicy(ctx, req); err != nil {
		return nil, err
	}
	// Attach the Inline policy
	log.V(1).Info("AssumeRole Policy is successfully updated")

	if err := i.ValidateAllowSameAccountDynamoDBAccess(ctx, req); err != nil {
		log.V(1).Error(err, "validation error")
		return nil, err
	}

	return i.AttachInlineRolePolicy(ctx, req)
}

// updateRoleSettings calls UpdateRole to set the role's description and max session duration.
func (i *IAM) updateRoleSettings(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "UpdateRole")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("initiating api call")

	input := &iam.UpdateRoleInput{
		RoleName:           aws.String(req.Name),
		MaxSessionDuration: aws.Int64(req.SessionDuration),
		Description:        aws.String(req.Description),
	}
	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		return err
	}
	_, err := i.Client.UpdateRole(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, "error in update roles")
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, "error in update role")
			//If access denied, one use case would be it is an existing role and we need to first attach permission boundary
		}
		return err
	}
	return nil
}

// updateAssumeRolePolicy calls UpdateAssumeRolePolicy to set the role's trust policy.
func (i *IAM) updateAssumeRolePolicy(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "UpdateRole")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call", "api", "UpdateAssumeRolePolicy")

	inputPolicy := &iam.UpdateAssumeRolePolicyInput{
		RoleName:       aws.String(req.Name),
		PolicyDocument: aws.String(req.TrustPolicy),
	}

	if err := inputPolicy.Validate(); err != nil {
		log.Error(err, "input validation failed")
		return err
	}

	_, err := i.Client.UpdateAssumeRolePolicy(inputPolicy)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())
		}
		return err
	}
	return nil
}

// getActions extracts actions from the statement entry
func getActions(action interface{}) []string {
	switch v := action.(type) {
	case string:
		return []string{v}
	case []interface{}:
		var actions []string
		for _, a := range v {
			if actionStr, ok := a.(string); ok {
				actions = append(actions, actionStr)
			}
		}
		return actions
	default:
		return []string{}
	}
}

// Helper function to validate if the policy has DynamoDB access
//
//  1. If existing policy has DynamoDB access to the IKS AWS account DynamoDB table, return nil
//
//  2. If new policy has DynamoDB access to the IKS AWS account DynamoDB table, but existing policy doesn't
//     have DynamoDB access to the IKS AWS account DynamoDB table, return error
func (i *IAM) ValidateAllowSameAccountDynamoDBAccess(ctx context.Context, req IAMRoleRequest) error {
	log := logging.Logger(ctx, "awsapi", "iam", "ValidateAllowSameAccountDynamoDBAccess")

	if !i.DisallowSameAccountDynamoDBAccess {
		log.V(1).Info("DisallowSameAccountDynamoDBAccess is disabled, allowing same-account DynamoDB access")
		return nil
	}

	role, err := i.Client.GetRole(&iam.GetRoleInput{
		RoleName: aws.String(req.Name),
	})
	if err != nil {
		log.V(1).Error(err, "get role failed")
		return fmt.Errorf("get role failed: %v", req.Name)
	}

	awsAccount, err := ExtractRoleAwsAccount(ctx, role)
	if err != nil {
		log.V(1).Error(err, "ExtractRoleAwsAccount failed")
		return err
	}

	existingPolicy, err := i.Client.GetRolePolicy(&iam.GetRolePolicyInput{
		PolicyName: aws.String(req.PolicyName),
		RoleName:   aws.String(req.Name),
	})
	if err != nil {
		log.V(1).Info("Failed to get the role policy. proceeding to create inline policy", "error", err)
		return nil
	}

	existingPolicyDoc, err := url.QueryUnescape(aws.StringValue(existingPolicy.PolicyDocument))
	if err != nil {
		log.Error(err, "Failed to decode policy document")
		return err
	}

	return validateSameAccountDynamoDBAccess(ctx, req, awsAccount, &existingPolicyDoc)
}

// validateSameAccountDynamoDBAccess rejects a new inline policy that grants DynamoDB access to
// the cluster's own AWS account unless the existing inline policy already did. existingPolicyDoc
// is the decoded existing inline policy, or nil if the role has none.
func validateSameAccountDynamoDBAccess(ctx context.Context, req IAMRoleRequest, awsAccount string, existingPolicyDoc *string) error {
	log := logging.Logger(ctx, "awsapi", "iam", "ValidateAllowSameAccountDynamoDBAccess")

	if existingPolicyDoc == nil {
		log.V(1).Info("No existing role policy. proceeding to create inline policy")
		return nil
	}
	log.V(1).Info("existing policy document", "policy", *existingPolicyDoc)
	log.V(1).Info("requested policy document", "policy", req.PermissionPolicy)

	// Check if the existing inline policy 'custom' has DynamoDB access
	if HasDynamoDBAccessByAccount(*existingPolicyDoc, awsAccount) {
		// Proceed to create inline policy
		log.V(1).Info("Existing policy has DynamoDB access to Cluster AWS account, allowing new policy", "existingPolicy", *existingPolicyDoc)
		return nil
	}

	if HasDynamoDBAccessByAccount(req.PermissionPolicy, awsAccount) {
		// Validate new input of custom inline policy
		log.V(1).Error(fmt.Errorf("validation error"), "existing policy doesn't have DynamoDB access to the same AWS account, and new permission policy has DynamoDB access to the same AWS account",
			"existingPolicy", *existingPolicyDoc, "newPolicy", req.PermissionPolicy)

		return fmt.Errorf("existing policy doesn't have DynamoDB access to the same AWS account, and new permission policy has DynamoDB access to the same AWS account")
	}

	return nil
}

// Helper function to check if the policy has DynamoDB access to a given AWS account DynamoDB table
func HasDynamoDBAccessByAccount(policy string, accountID string) bool {
	var policyDoc PolicyDocument
	err := json.Unmarshal([]byte(policy), &policyDoc)
	if err != nil {
		return false
	}

	for _, statement := range policyDoc.Statement {
		if statement.Effect == "Allow" {
			actions := getActions(statement.Action)
			for _, action := range actions {
				if strings.HasPrefix(action, "dynamodb:") {
					// Check if the resource is a DynamoDB table in the given AWS account
					switch resources := statement.Resource.(type) {
					case string:
						if resourceHasDynamoDBAccessByAccount(resources, accountID) {
							return true
						}
					case []interface{}:
						for _, resource := range resources {
							if resourceStr, ok := resource.(string); ok {
								if resourceHasDynamoDBAccessByAccount(resourceStr, accountID) {
									return true
								}
							}
						}
					}
				}
			}
		}
	}

	return false
}

func resourceHasDynamoDBAccessByAccount(resourceStr, accountID string) bool {
	return strings.Contains(resourceStr, fmt.Sprintf(":%s:table/", accountID)) || strings.Contains(resourceStr, "*:table/") || resourceStr == "*"
}

func ExtractRoleAwsAccount(ctx context.Context, role *iam.GetRoleOutput) (string, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "UpdateRole")

	arn := role.Role.Arn
	// Extract AWS account ID from ARN
	arnParts := strings.Split(aws.StringValue(arn), ":")
	if len(arnParts) < 5 {
		log.Error(fmt.Errorf("invalid ARN format"), "ARN", arn)
		return "", fmt.Errorf("invalid ARN format")
	}
	accountID := arnParts[4]
	log.V(1).Info("Extracted AWS account ID from ARN", "accountID", accountID)

	return accountID, nil
}

// AttachInlineRolePolicy function attaches inline policy to the role
func (i *IAM) AttachInlineRolePolicy(ctx context.Context, req IAMRoleRequest) (*IAMRoleResponse, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "AttachInlineRolePolicy")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")
	input := &iam.PutRolePolicyInput{
		RoleName:       aws.String(req.Name),
		PolicyName:     aws.String(req.PolicyName),
		PolicyDocument: aws.String(req.PermissionPolicy),
	}

	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		return nil, err
	}
	_, err := i.Client.PutRolePolicy(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeMalformedPolicyDocumentException:
				log.Error(err, iam.ErrCodeMalformedPolicyDocumentException)
			case iam.ErrCodeUnmodifiableEntityException:
				log.Error(err, iam.ErrCodeUnmodifiableEntityException)
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		}
		return nil, err
	}
	log.V(1).Info("Successfully completed attaching InlineRolePolicy")
	return &IAMRoleResponse{}, nil
}

// CreateRole will try to create an IAM Role, or return back Nil if it can not be created
func (i *IAM) CreateRole(ctx context.Context, req IAMRoleRequest) (*iam.CreateRoleOutput, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "CreateRole")
	log = log.WithValues("roleName", req.Name)

	input := &iam.CreateRoleInput{
		AssumeRolePolicyDocument: aws.String(req.TrustPolicy),
		RoleName:                 aws.String(req.Name),
		Description:              aws.String(req.Description),
		MaxSessionDuration:       aws.Int64(req.SessionDuration),
		PermissionsBoundary:      aws.String(req.ManagedPermissionBoundaryPolicy),
	}

	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		return nil, err
	}

	// If the role already exists - we'll figure that out based on the error that is returned by AWS.
	log.V(1).Info("Initiating api call")
	resp, err := i.Client.CreateRole(input)

	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			// Update the role to the latest spec if it is existed already
			case iam.ErrCodeEntityAlreadyExistsException:
				log.Info(iam.ErrCodeEntityAlreadyExistsException)
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		}

		return nil, err
	}
	log.V(1).Info("Successfully created the role")

	return resp, nil
}

// GetRole gets the role from aws iam
func (i *IAM) GetRole(ctx context.Context, req IAMRoleRequest) (*iam.GetRoleOutput, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "GetRole")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")
	// First get the iam role policy on the AWS IAM side
	input := &iam.GetRoleInput{
		RoleName: aws.String(req.Name),
	}

	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		//should log the error
		return nil, err
	}

	resp, err := i.Client.GetRole(input)
	if err != nil {
		return nil, err
	}
	log.V(1).Info("Successfully able to get the role")

	return resp, nil
}

// GetRolePolicy gets the role from aws iam
func (i *IAM) GetRolePolicy(ctx context.Context, req IAMRoleRequest) (*string, error) {
	log := logging.Logger(ctx, "awsapi", "iam", "GetRolePolicy")
	log = log.WithValues("roleName", req.Name)
	log.V(1).Info("Initiating api call")
	// First get the iam role policy on the AWS IAM side
	input := &iam.GetRolePolicyInput{
		PolicyName: aws.String(req.PolicyName),
		RoleName:   aws.String(req.Name),
	}

	if err := input.Validate(); err != nil {
		log.Error(err, "input validation failed")
		//should log the error
		return nil, err
	}

	resp, err := i.Client.GetRolePolicy(input)

	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		}

		return nil, err
	}
	log.V(1).Info("Successfully able to get the policy")

	return resp.PolicyDocument, nil
}

// AttachManagedRolePolicy function attaches managed policy to the role
func (i *IAM) AttachManagedRolePolicy(ctx context.Context, policyArn string, roleName string) error {
	log := logging.Logger(ctx, "awsapi", "iam", "AttachManagedRolePolicy")
	log = log.WithValues("roleName", roleName, "policyName", policyArn)
	log.V(1).Info("Initiating api call")

	_, err := i.Client.AttachRolePolicy(&iam.AttachRolePolicyInput{
		RoleName:  aws.String(roleName),
		PolicyArn: aws.String(policyArn),
	})

	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.Error(err, iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeInvalidInputException:
				log.Error(err, iam.ErrCodeInvalidInputException)
			case iam.ErrCodeUnmodifiableEntityException:
				log.Error(err, iam.ErrCodeUnmodifiableEntityException)
			case iam.ErrCodePolicyNotAttachableException:
				log.Error(err, iam.ErrCodePolicyNotAttachableException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		}
		return err
	}
	log.V(1).Info("Successfully attached managed policies")
	return nil
}

// DeleteRole function deletes the role in the account
func (i *IAM) DeleteRole(ctx context.Context, roleName string) error {
	log := logging.Logger(ctx, "awsapi", "iam", "DeleteRole")
	log = log.WithValues("roleName", roleName)
	log.V(1).Info("Initiating api call")

	//Check if role exists

	managedPolicyList, err := i.Client.ListAttachedRolePolicies(&iam.ListAttachedRolePoliciesInput{
		RoleName: aws.String(roleName),
	})

	if err != nil {
		if strings.Contains(err.Error(), "NoSuchEntity") {
			log.Info("Role doesn't exist in the target account", "role_name", roleName)
			return nil
		} else {
			log.Error(err, "Unable to list attached managed policies for role")
			return err
		}
	}
	log.V(1).Info("listing attached policies", "policyList", managedPolicyList.AttachedPolicies)

	// Detach managed policies
	for _, policy := range managedPolicyList.AttachedPolicies {
		if err := i.DetachRolePolicy(ctx, aws.StringValue(policy.PolicyArn), roleName); err != nil {
			log.Error(err, "Unable to delete the policy", "policyName", aws.StringValue(policy.PolicyName))
			return err
		}
	}

	inlinePolicies, err := i.Client.ListRolePolicies(&iam.ListRolePoliciesInput{
		RoleName: aws.String(roleName),
	})
	if err != nil {
		log.Error(err, "Unable to list inline policies for role")
		return err
	}

	// Delete inline policies
	for _, inlinePolicy := range inlinePolicies.PolicyNames {
		if err := i.DeleteInlinePolicy(ctx, aws.StringValue(inlinePolicy), roleName); err != nil {
			log.Error(err, "Unable to delete the policy", "policyName", aws.StringValue(inlinePolicy))
			return err
		}
	}

	input := &iam.DeleteRoleInput{
		RoleName: aws.String(roleName),
	}

	_, err = i.Client.DeleteRole(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeNoSuchEntityException:
				//This is ok
				err = nil
				log.V(1).Info(iam.ErrCodeNoSuchEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		}
		return err
	}
	log.V(1).Info("Successfully deleted the role")
	return nil
}

// DeleteInlinePolicy function deletes inline policy
func (i *IAM) DeleteInlinePolicy(ctx context.Context, policyName string, roleName string) error {
	log := logging.Logger(ctx, "awsapi", "iam", "DeleteInlinePolicy")
	log = log.WithValues("roleName", roleName, "policyName", policyName)
	log.V(1).Info("Initiating api call")

	input := &iam.DeleteRolePolicyInput{
		PolicyName: aws.String(policyName),
		RoleName:   aws.String(roleName),
	}

	_, err := i.Client.DeleteRolePolicy(input)
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.V(1).Info(iam.ErrCodeNoSuchEntityException)
				// This is ok
				return nil
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeUnmodifiableEntityException:
				log.Error(err, iam.ErrCodeUnmodifiableEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())
		}
		return err
	}

	log.V(1).Info("Successfully deleted inline policy")
	return nil
}

// DetachRolePolicy detaches a policy from role
func (i *IAM) DetachRolePolicy(ctx context.Context, policyArn string, roleName string) error {
	log := logging.Logger(ctx, "awsapi", "iam", "DetachRolePolicy")
	log = log.WithValues("roleName", roleName, "policyArn", policyArn)
	log.V(1).Info("Initiating api call")

	_, err := i.Client.DetachRolePolicy(&iam.DetachRolePolicyInput{
		PolicyArn: aws.String(policyArn),
		RoleName:  aws.String(roleName),
	})
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeNoSuchEntityException:
				log.V(1).Info(iam.ErrCodeNoSuchEntityException)
				// This is ok
				return nil
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeUnmodifiableEntityException:
				log.Error(err, iam.ErrCodeUnmodifiableEntityException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())
		}
		return err
	}

	log.V(1).Info("Successfully detached policy")
	return nil
}

// CreateOIDCProvider creates OIDC IDP provider with AWS IAM
func (i *IAM) CreateOIDCProvider(ctx context.Context, url string, aud string, certThumpPrint string) error {
	log := logging.Logger(ctx, "awsapi.iam", "CreateOIDCProvider")
	log = log.WithValues("url", url, "aud", aud)
	log.V(1).Info("Creating OIDC Provider with AWS IAM")

	input := &iam.CreateOpenIDConnectProviderInput{
		ClientIDList:   []*string{aws.String(aud)},
		ThumbprintList: []*string{aws.String(certThumpPrint)},
		Url:            aws.String(url),
	}

	result, err := i.Client.CreateOpenIDConnectProvider(input)
	idpAlreadyExists := false
	if err != nil {
		if aerr, ok := err.(awserr.Error); ok {
			switch aerr.Code() {
			case iam.ErrCodeInvalidInputException:
				log.Error(err, iam.ErrCodeInvalidInputException)
			case iam.ErrCodeEntityAlreadyExistsException:
				log.Info("OIDC Provider already exists with this url. This should be okay")
				idpAlreadyExists = true
			case iam.ErrCodeLimitExceededException:
				log.Error(err, iam.ErrCodeLimitExceededException)
			case iam.ErrCodeServiceFailureException:
				log.Error(err, iam.ErrCodeServiceFailureException)
			default:
				log.Error(err, aerr.Error())
			}
		} else {
			// Print the error, cast err to awserr.Error to get the Code and
			// Message from an error.
			log.Error(err, err.Error())
		}

		if !idpAlreadyExists {
			return err
		}
	}
	if idpAlreadyExists {
		log.Info("OIDC Provider already exists. skipping")
		return nil
	}

	//Print the ARN very first time
	log.Info("OIDC Provider created successfully", "Arn", aws.StringValue(result.OpenIDConnectProviderArn))

	return nil
}
