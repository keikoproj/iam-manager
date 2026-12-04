package config

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/go-logr/logr"
	v1 "k8s.io/api/core/v1"
	"k8s.io/client-go/tools/cache"

	"github.com/keikoproj/iam-manager/pkg/awsapi"
	"github.com/keikoproj/iam-manager/pkg/k8s"
	"github.com/keikoproj/iam-manager/pkg/logging"
)

var (
	Props           *Properties
	PolicyARNFormat = "arn:aws:iam::%s:policy/%s"
)

type Properties struct {
	allowedPolicyAction               []string
	restrictedPolicyResources         []string
	restrictedS3Resources             []string
	awsAccountID                      string
	managedPolicies                   []string
	managedPermissionBoundaryPolicy   string
	awsRegion                         string
	isWebhookEnabled                  string
	maxRolesAllowed                   int
	controllerDesiredFrequency        int
	maxConcurrentReconciles           int
	resyncPeriodSeconds               int
	clusterName                       string
	isIRSAEnabled                     string
	clusterOIDCIssuerUrl              string
	defaultTrustPolicy                string
	iamRolePattern                    string
	isIRSARegionalEndpointDisabled    string
	disallowSameAccountDynamoDBAccess string
	resyncShortCircuitEnabled         string
	resyncPredicateEnabled            string
}

func init() {
	log := logging.Logger(context.Background(), "internal.config.properties", "init")

	if os.Getenv("LOCAL") != "" {
		err := LoadProperties("LOCAL")
		if err != nil {
			log.Error(err, "failed to load properties for local environment")
			return
		}
		log.Info("Loaded properties in init func for tests")
		return
	}

	k8sClient, err := k8s.NewK8sClient()
	if err != nil {
		log.Error(err, "unable to create new k8s client")
		panic(err)
	}
	res := k8sClient.GetConfigMap(context.Background(), IamManagerNamespaceName, IamManagerConfigMapName)

	// load properties into a global variable
	err = LoadProperties("", res)
	if err != nil {
		log.Error(err, "failed to load properties")
		panic(err)
	}
	log.Info("Loaded properties in init func")
}

func LoadProperties(env string, cm ...*v1.ConfigMap) error {
	log := logging.Logger(context.Background(), "internal.config.properties", "LoadProperties")

	// for local testing
	if env != "" {
		Props = &Properties{
			allowedPolicyAction:             strings.Split(os.Getenv("ALLOWED_POLICY_ACTION"), separator),
			restrictedPolicyResources:       strings.Split(os.Getenv("RESTRICTED_POLICY_RESOURCES"), separator),
			restrictedS3Resources:           strings.Split(os.Getenv("RESTRICTED_S3_RESOURCES"), separator),
			awsAccountID:                    os.Getenv("AWS_ACCOUNT_ID"),
			managedPolicies:                 strings.Split(os.Getenv("MANAGED_POLICIES"), separator),
			managedPermissionBoundaryPolicy: os.Getenv("MANAGED_PERMISSION_BOUNDARY_POLICY"),
			awsRegion:                       os.Getenv("AWS_REGION"),
			isWebhookEnabled:                os.Getenv("ENABLE_WEBHOOK"),
			clusterName:                     os.Getenv("CLUSTER_NAME"),
			clusterOIDCIssuerUrl:            os.Getenv("CLUSTER_OIDC_ISSUER_URL"),
			defaultTrustPolicy:              os.Getenv("DEFAULT_TRUST_POLICY"),
			iamRolePattern:                  os.Getenv("IAM_ROLE_PATTERN"),
			isIRSARegionalEndpointDisabled:  os.Getenv("IRSA_REGIONAL_ENDPOINT_DISABLED"),
		}
		return nil
	}

	if len(cm) == 0 || cm[0] == nil {
		log.Error(fmt.Errorf("config map cannot be nil"), "config map cannot be nil")
		return fmt.Errorf("config map cannot be nil")
	}

	allowedPolicyAction := strings.Split(cm[0].Data[propertyIamPolicyWhitelist], separator)
	restrictedPolicyResources := strings.Split(cm[0].Data[propertyIamPolicyBlacklist], separator)
	restrictedS3Resources := strings.Split(cm[0].Data[propertyIamPolicyS3Restricted], separator)
	clusterName := cm[0].Data[propertyClusterName]
	defaultTrustPolicy := cm[0].Data[propertyDefaultTrustPolicy]
	Props = &Properties{
		allowedPolicyAction:       allowedPolicyAction,
		restrictedPolicyResources: restrictedPolicyResources,
		restrictedS3Resources:     restrictedS3Resources,
		clusterName:               clusterName,
		defaultTrustPolicy:        defaultTrustPolicy,
	}

	//Defaults
	isWebhook := cm[0].Data[propertyWebhookEnabled]
	if isWebhook == "true" {
		Props.isWebhookEnabled = "true"
	} else {
		Props.isWebhookEnabled = "false"
	}

	awsRegion := cm[0].Data[propertyAwsRegion]
	if awsRegion != "" {
		Props.awsRegion = awsRegion
	} else {
		Props.awsRegion = "us-west-2"
	}

	maxRolesAllowed := cm[0].Data[propertyMaxIamRoles]
	if maxRolesAllowed != "" {
		maxRolesAllowed, err := strconv.Atoi(maxRolesAllowed)
		if err != nil {
			return err
		}
		Props.maxRolesAllowed = maxRolesAllowed
	} else {
		Props.maxRolesAllowed = 1
	}

	controllerDesiredFreq := cm[0].Data[propertyDesiredStateFrequency]
	if controllerDesiredFreq != "" {
		controllerDesiredFreq, err := strconv.Atoi(controllerDesiredFreq)
		if err != nil {
			return err
		}
		Props.controllerDesiredFrequency = controllerDesiredFreq
	} else {
		Props.controllerDesiredFrequency = 1800
	}

	maxConcurrentReconciles := cm[0].Data[propertyMaxConcurrentReconciles]
	if maxConcurrentReconciles != "" {
		n, parseErr := strconv.Atoi(maxConcurrentReconciles)
		if parseErr != nil {
			return parseErr
		}
		if n < 1 {
			n = 1
		}
		Props.maxConcurrentReconciles = n
	} else {
		Props.maxConcurrentReconciles = DefaultMaxConcurrentReconciles
	}

	resyncPeriod := cm[0].Data[propertyResyncPeriod]
	if resyncPeriod != "" {
		n, parseErr := strconv.Atoi(resyncPeriod)
		if parseErr != nil {
			return parseErr
		}
		if n < 0 {
			n = 0
		}
		Props.resyncPeriodSeconds = n
	} else {
		Props.resyncPeriodSeconds = DefaultResyncPeriodSeconds
	}

	awsAccountID := cm[0].Data[propertyAWSAccountID]
	// Load AWS account ID
	if Props.awsAccountID == "" && awsAccountID == "" {
		awsAccountID, err := awsapi.NewSTS(Props.awsRegion).GetAccountID(context.Background())
		if err != nil {
			return err
		}
		Props.awsAccountID = awsAccountID
	} else {
		Props.awsAccountID = awsAccountID
	}

	iamRolePattern := cm[0].Data[propertyIamRolePattern]
	if iamRolePattern == "" {
		Props.iamRolePattern = "k8s-{{ .ObjectMeta.Name }}"
	} else {
		Props.iamRolePattern = iamRolePattern
	}

	managedPermissionBoundaryPolicyArn := cm[0].Data[propertyPermissionBoundary]

	if managedPermissionBoundaryPolicyArn == "" {
		managedPermissionBoundaryPolicyArn = fmt.Sprintf(PolicyARNFormat, awsAccountID, "k8s-iam-manager-cluster-permission-boundary")
	}

	if !strings.HasPrefix(managedPermissionBoundaryPolicyArn, "arn:aws:iam::") {
		managedPermissionBoundaryPolicyArn = fmt.Sprintf(PolicyARNFormat, awsAccountID, managedPermissionBoundaryPolicyArn)
	}

	Props.managedPermissionBoundaryPolicy = managedPermissionBoundaryPolicyArn

	managedPolicies := strings.Split(cm[0].Data[propertyManagedPolicies], separator)
	for i := range managedPolicies {
		if managedPolicies[i] != "" {
			if !strings.HasPrefix(managedPolicies[i], "arn:aws:iam::") {
				managedPolicies[i] = fmt.Sprintf(PolicyARNFormat, awsAccountID, managedPolicies[i])
			}
		}
	}
	Props.managedPolicies = managedPolicies

	isIRSAEnabled := cm[0].Data[propertyIRSAEnabled]
	if isIRSAEnabled == "true" {
		Props.isIRSAEnabled = "true"
	} else {
		Props.isIRSAEnabled = "false"
	}

	oidcUrl := cm[0].Data[propertyK8sClusterOIDCIssuerUrl]
	if isIRSAEnabled == "true" && oidcUrl == "" {
		if clusterName == "" {
			return fmt.Errorf("cluster name must be provided when IRSA is enabled to retrieve the OIDC url")
		}
		//call EKS describe cluster and get the OIDC URL
		res, err := awsapi.NewEKS(Props.awsRegion).DescribeCluster(context.Background(), clusterName)
		if err != nil {
			return err
		}
		oidcUrl = *res.Cluster.Identity.Oidc.Issuer
	}
	Props.clusterOIDCIssuerUrl = oidcUrl

	isIRSARegionalEndpointDisabled := cm[0].Data[propertyIRSARegionalEndpointDisabled]
	if isIRSARegionalEndpointDisabled == "true" {
		Props.isIRSARegionalEndpointDisabled = "true"
	} else {
		Props.isIRSARegionalEndpointDisabled = "false"
	}

	disallowSameAccountDynamoDBAccess := cm[0].Data[propertyDisallowSameAccountDynamoDBAccess]
	if disallowSameAccountDynamoDBAccess == "true" {
		Props.disallowSameAccountDynamoDBAccess = "true"
	} else {
		Props.disallowSameAccountDynamoDBAccess = "false"
	}

	// Resync-optimization feature flags. Default false so existing behavior is preserved.
	if cm[0].Data[propertyResyncShortCircuitEnabled] == "true" {
		Props.resyncShortCircuitEnabled = "true"
	} else {
		Props.resyncShortCircuitEnabled = "false"
	}

	if cm[0].Data[propertyResyncPredicateEnabled] == "true" {
		Props.resyncPredicateEnabled = "true"
	} else {
		Props.resyncPredicateEnabled = "false"
	}

	return nil
}

func (p *Properties) AllowedPolicyAction() []string {
	return p.allowedPolicyAction
}

func (p *Properties) RestrictedPolicyResources() []string {
	return p.restrictedPolicyResources
}

func (p *Properties) RestrictedS3Resources() []string {
	return p.restrictedS3Resources
}

func (p *Properties) ManagedPolicies() []string {
	return p.managedPolicies
}

func (p *Properties) AWSAccountID() string {
	return p.awsAccountID
}

func (p *Properties) ManagedPermissionBoundaryPolicy() string {
	return p.managedPermissionBoundaryPolicy
}

func (p *Properties) AWSRegion() string {
	return p.awsRegion
}

func (p *Properties) IsWebHookEnabled() bool {
	resp := false
	if p.isWebhookEnabled == "true" {
		resp = true
	}
	return resp
}

func (p *Properties) IamRolePattern() string {
	return p.iamRolePattern
}

func (p *Properties) MaxRolesAllowed() int {
	return p.maxRolesAllowed
}

func (p *Properties) ControllerDesiredFrequency() int {
	return p.controllerDesiredFrequency
}

// MaxConcurrentReconciles returns max concurrent reconciles for the Iamrole controller (1–20). Default 10.
func (p *Properties) MaxConcurrentReconciles() int {
	return p.maxConcurrentReconciles
}

// ResyncPeriod returns the cache resync period for controller-runtime. 0 means disable resync.
// Caller must not modify the returned pointer.
func (p *Properties) ResyncPeriod() *time.Duration {
	if p.resyncPeriodSeconds == 0 {
		zero := time.Duration(0)
		return &zero
	}
	d := time.Duration(p.resyncPeriodSeconds) * time.Second
	return &d
}

// ResyncPeriodSeconds returns the cache resync period in seconds. 0 means disabled.
func (p *Properties) ResyncPeriodSeconds() int {
	return p.resyncPeriodSeconds
}

// LogStartupConfig dumps the loaded config to the given logger at startup.
func (p *Properties) LogStartupConfig(log logr.Logger) {
	if p == nil {
		return
	}
	log.Info("config loaded",
		"aws.region", p.AWSRegion(),
		"aws.accountId", p.AWSAccountID(),
		"cluster.name", p.ClusterName(),
		"k8s.cluster.oidc.issuer.url", p.OIDCIssuerUrl(),
		"webhook.enabled", p.IsWebHookEnabled(),
		"iam.irsa.enabled", p.IsIRSAEnabled(),
		"iam.irsa.regional.endpoint.disabled", p.IsIRSARegionalEndpointDisabled(),
		"iam.role.pattern", p.IamRolePattern(),
		"iam.role.max.limit.per.namespace", p.MaxRolesAllowed(),
		"controller.desired.frequency", p.ControllerDesiredFrequency(),
		"controller.max.concurrent.reconciles", p.MaxConcurrentReconciles(),
		"controller.resync.period", p.ResyncPeriodSeconds(),
		"iam.managed.permission.boundary.policy", p.ManagedPermissionBoundaryPolicy(),
		"iam.default.trust.policy.length", len(p.DefaultTrustPolicy()),
		"allowed.policy.actions", p.AllowedPolicyAction(),
		"restricted.policy.resources", p.RestrictedPolicyResources(),
		"restricted.s3.resources", p.RestrictedS3Resources(),
		"managed.policies", p.ManagedPolicies(),
		"iam.policy.dynamodb.same.account.disallow", p.DisallowSameAccountDynamoDBAccess(),
		"controller.resync.shortcircuit.enabled", p.IsResyncShortCircuitEnabled(),
		"controller.resync.predicate.enabled", p.IsResyncPredicateEnabled(),
	)
}

func (p *Properties) IsIRSAEnabled() bool {
	resp := false
	if p.isIRSAEnabled == "true" {
		resp = true
	}
	return resp
}

func (p *Properties) IsIRSARegionalEndpointDisabled() bool {
	resp := false
	if p.isIRSARegionalEndpointDisabled == "true" {
		resp = true
	}
	return resp
}

func (p *Properties) ClusterName() string {
	return p.clusterName
}

func (p *Properties) OIDCIssuerUrl() string {
	return p.clusterOIDCIssuerUrl
}

func (p *Properties) DefaultTrustPolicy() string {
	return p.defaultTrustPolicy
}

func (p *Properties) DisallowSameAccountDynamoDBAccess() bool {
	resp := false
	if p.disallowSameAccountDynamoDBAccess == "true" {
		resp = true
	}
	return resp
}

// IsResyncShortCircuitEnabled reports whether the Ready-path short-circuit
// is enabled. When true, the reconcile loop skips the AWS GetRole /
// GetRolePolicy verification if the hash of the CR's spec and Iamrole-owned
// annotations matches the hash recorded after the last successful reconcile.
func (p *Properties) IsResyncShortCircuitEnabled() bool {
	return p.resyncShortCircuitEnabled == "true"
}

// IsResyncPredicateEnabled reports whether the resync-event predicate is
// enabled. When true, the controller drops watch events whose
// ResourceVersion did not change, i.e. periodic informer resyncs with no
// underlying write.
func (p *Properties) IsResyncPredicateEnabled() bool {
	return p.resyncPredicateEnabled == "true"
}

func RunConfigMapInformer(ctx context.Context) {
	log := logging.Logger(context.Background(), "internal.config.properties", "RunConfigMapInformer")
	cmInformer := k8s.GetConfigMapInformer(ctx, IamManagerNamespaceName, IamManagerConfigMapName)
	if _, err := cmInformer.AddEventHandler(cache.ResourceEventHandlerFuncs{
		UpdateFunc: updateProperties,
	}); err != nil {
		log.Error(err, "failed to add config map event handler")
	}
	log.Info("Starting config map informer")
	cmInformer.Run(ctx.Done())
	log.Info("Cancelling config map informer")
}

func updateProperties(old, new interface{}) {
	log := logging.Logger(context.Background(), "internal.config.properties", "updateProperties")
	oldCM := old.(*v1.ConfigMap)
	newCM := new.(*v1.ConfigMap)
	if oldCM.ResourceVersion == newCM.ResourceVersion {
		return
	}
	log.Info("Updating config map", "new revision ", newCM.ResourceVersion)
	err := LoadProperties("", newCM)
	if err != nil {
		log.Error(err, "failed to update config map")
	}
}
