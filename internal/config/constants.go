package config

// Global constants
const (
	// InlinePolicyName defines user managed inline policy
	InlinePolicyName = "custom"

	// IamManagerNamespaceName is the namespace name where iam-manager controllers are running
	IamManagerNamespaceName = "iam-manager-system"

	// IamManagerConfigMapName is the config map name for iam-manager namespace
	IamManagerConfigMapName = "iam-manager-iamroles-v1alpha1-configmap"
)

const (
	// iam policy action prefix
	propertyIamPolicyWhitelist = "iam.policy.action.prefix.whitelist"

	// iam policy to blacklist resource
	propertyIamPolicyBlacklist = "iam.policy.resource.blacklist"

	// iam policy for restricting s3 resources
	propertyIamPolicyS3Restricted = "iam.policy.s3.restricted.resource"

	// aws region
	propertyAwsRegion = "aws.region"

	//enable webhook property
	propertyAWSAccountID = "aws.accountId"

	// user managed policies
	propertyManagedPolicies = "iam.managed.policies"

	// user managed permission boundary policy
	propertyPermissionBoundary = "iam.managed.permission.boundary.policy"

	//enable webhook property
	propertyWebhookEnabled = "webhook.enabled"

	//golang-templated pattern to use for iam role name generation
	propertyIamRolePattern = "iam.role.pattern"

	//max allowed aws iam roles per namespace
	propertyMaxIamRoles = "iam.role.max.limit.per.namespace"

	//propertyDesiredStateFrequency is a configurable param to make sure to check the external state (in seconds). default to 30 mins (1800 seconds)
	propertyDesiredStateFrequency = "controller.desired.frequency"

	// propertyMaxConcurrentReconciles limits concurrent reconciles for the Iamrole controller (alphabet + dot only)
	propertyMaxConcurrentReconciles = "controller.max.concurrent.reconciles"

	// propertyResyncPeriod is the cache resync period in seconds; 0 disables resync (controller-runtime)
	propertyResyncPeriod = "controller.resync.period"

	//propertyClusterName can be used to set cluster name
	propertyClusterName = "k8s.cluster.name"

	//propertyIRSAEnabled can be used to enable/disable IRSA support by IAM-Manager
	propertyIRSAEnabled = "iam.irsa.enabled"

	//propertyK8sClusterOIDCIssuerUrl can be used to provide OIDC issuer url
	propertyK8sClusterOIDCIssuerUrl = "k8s.cluster.oidc.issuer.url"

	//propertyDefaultTrustPolicy can be used to provide default trust policy
	propertyDefaultTrustPolicy = "iam.default.trust.policy"

	//propertyIRSAaRegionalEndpointDisabled can be used to disable sts regional endpoints for service accounts, and use global endpoint in us-east-1 instead
	propertyIRSARegionalEndpointDisabled = "iam.irsa.regional.endpoint.disabled"

	//propertyDisallowSameAccountDynamoDBAccess can be used to enable validation that prevents adding same-account DynamoDB access when it wasn't previously allowed
	propertyDisallowSameAccountDynamoDBAccess = "iam.policy.dynamodb.same.account.disallow"

	// Skip the AWS GetRole/GetRolePolicy verification on the Ready reconcile
	// path when the hash of the CR inputs (spec + Iamrole-owned annotations)
	// matches the hash recorded in status after the last successful reconcile.
	// Speeds up cron-driven resync and any idle reconcile where nothing has
	// changed. While enabled, drift made outside the controller (in AWS or
	// on the IRSA ServiceAccount) is not repaired by the cron. Opt-in.
	propertyResyncShortCircuitEnabled = "controller.resync.shortcircuit.enabled"

	// Drop watch events from periodic informer resync (ResourceVersion
	// unchanged) before they enter the workqueue. Lossless because every real
	// apiserver write bumps ResourceVersion. Opt-in.
	propertyResyncPredicateEnabled = "controller.resync.predicate.enabled"
)

const (
	separator = ","

	OIDCAudience = "sts.amazonaws.com"

	IRSAAnnotation = "iam.amazonaws.com/irsa-service-account"

	IamManagerPrivilegedNamespaceAnnotation = "iammanager.keikoproj.io/privileged"

	IamManagerTagsAnnotation = "iammanager.keikoproj.io/tags"

	IRSARegionalEndpointAnnotation = "eks.amazonaws.com/sts-regional-endpoints"
	// IamManagerRoleNameSuffixAnnotation appends a suffix to the templated
	// AWS IAM role name produced by `iam.role.pattern`. Lets a single
	// namespace host multiple Iamrole CRs that produce distinct AWS role
	// names without changing the cluster-wide naming template. Opt-in
	// per CR; CRs without this annotation are unaffected.
	IamManagerRoleNameSuffixAnnotation = "iammanager.keikoproj.io/additional-role"
)

// IamroleOwnedAnnotations lists the annotations on an Iamrole CR that change
// what the controller writes to AWS. They are hashed with the spec to decide
// whether a Ready CR needs reconciling. Add any new Iamrole annotation that
// the controller reads to this list.
var IamroleOwnedAnnotations = []string{
	IRSAAnnotation,
	IamManagerTagsAnnotation,
	IamManagerRoleNameSuffixAnnotation,
}

const (
	ControllerMinimumDesiredFrequency = 1800

	// DefaultMaxConcurrentReconciles is the default max concurrent reconciles for the Iamrole controller when not set in config.
	DefaultMaxConcurrentReconciles = 10

	// DefaultResyncPeriodSeconds is the default cache resync period in seconds (10 hours). Use 0 in config to disable resync.
	DefaultResyncPeriodSeconds = 36000
)
