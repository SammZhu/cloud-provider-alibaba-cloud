package base

import (
	"errors"
	"os"
	"regexp"
	"sync"

	openapi "github.com/alibabacloud-go/darabonba-openapi/v2/client"
	legacy "github.com/aliyun/alibaba-cloud-sdk-go/sdk/auth/credentials"
	sdk "github.com/aliyun/credentials-go/credentials"
	"github.com/aliyun/credentials-go/credentials/providers"
	cfg "k8s.io/cloud-provider-alibaba-cloud/pkg/config"
)

var errIdentity = errors.New("invalid or mixed CCM OIDC configuration")
var errExchange = errors.New("CCM OIDC credential exchange failed")

// Both SDK generations share one synchronized provider. The vendored SDK
// rereads the projected token during refresh. Never log raw STS responses.
type workloadCredentials struct {
	mu     sync.Mutex
	source providers.CredentialsProvider
}

func (p *workloadCredentials) GetProviderName() string { return "oidc_role_arn" }
func (p *workloadCredentials) GetCredentials() (*providers.Credentials, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	c, err := p.source.GetCredentials()
	if err != nil || c == nil || c.AccessKeyId == "" || c.AccessKeySecret == "" || c.SecurityToken == "" {
		return nil, errExchange
	}
	copy := *c
	return &copy, nil
}

type legacyAdapter struct{ *workloadCredentials }

func (a legacyAdapter) GetCredentials() (*legacy.Credentials, error) {
	c, err := a.workloadCredentials.GetCredentials()
	if err != nil {
		return nil, err
	}
	return &legacy.Credentials{AccessKeyId: c.AccessKeyId, AccessKeySecret: c.AccessKeySecret, SecurityToken: c.SecurityToken, ProviderName: a.GetProviderName()}, nil
}

func (p *workloadCredentials) openAPI(region, network string) *openapi.Config {
	config := openapiCfg(region, &legacy.StsTokenCredential{}, network)
	config.AccessKeyId, config.AccessKeySecret, config.SecurityToken = nil, nil, nil
	config.Credential = sdk.FromCredentialsProvider(p.GetProviderName(), p)
	return config
}

func workloadProvider() (*workloadCredentials, error) {
	mode, explicit := os.LookupEnv("CCM_CREDENTIAL_MODE")
	issuer, hasIssuer := os.LookupEnv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN")
	path, hasToken := os.LookupEnv("ALIBABA_CLOUD_OIDC_TOKEN_FILE")
	if !explicit && !hasIssuer && !hasToken {
		return nil, nil
	}
	if explicit && mode != "oidc" {
		return nil, errIdentity
	}
	global := cfg.CloudCFG.Global
	if global.AccessKeyID != "" || global.AccessKeySecret != "" || global.UID != "" {
		return nil, errIdentity
	}
	if _, err := os.Stat(AddonTokenFilePath); !os.IsNotExist(err) {
		return nil, errIdentity
	}
	for _, k := range []string{AccessKeyID, AccessKeySecret, "ALIBABA_CLOUD_ACCESS_KEY_ID", "ALIBABA_CLOUD_ACCESS_KEY_SECRET", "ALIBABA_CLOUD_SECURITY_TOKEN", "ALIBABA_CLOUD_CREDENTIALS_URI", "ECS_ENDPOINT", "VPC_ENDPOINT", "SLB_ENDPOINT", "NLB_ENDPOINT", "EFLO_CONTROLLER_ENDPOINT"} {
		if os.Getenv(k) != "" {
			return nil, errIdentity
		}
	}
	if scheme := os.Getenv("ALICLOUD_CLIENT_SCHEME"); scheme != "" && scheme != "HTTPS" {
		return nil, errIdentity
	}
	role := os.Getenv("ALIBABA_CLOUD_ROLE_ARN")
	endpoint := os.Getenv("ALIBABA_CLOUD_STS_ENDPOINT")
	region := os.Getenv("ALIBABA_CLOUD_STS_REGION")
	match := regexp.MustCompile(`^acs:ram::([0-9]{16}):oidc-provider/(ocp-[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12})$`).FindStringSubmatch(issuer)
	if match == nil || role != "acs:ram::"+match[1]+":role/"+match[2]+"-p2-ccm" ||
		path != "/var/run/oidc/token" || !regexp.MustCompile(`^cn-[a-z0-9-]+$`).MatchString(region) ||
		(endpoint != "sts."+region+".aliyuncs.com" && endpoint != "sts-vpc."+region+".aliyuncs.com") {
		return nil, errIdentity
	}
	return newWorkloadProvider(issuer, role, path, endpoint)
}

func newWorkloadProvider(issuer, role, path, endpoint string) (*workloadCredentials, error) {
	provider, err := providers.NewOIDCCredentialsProviderBuilder().WithOIDCProviderARN(issuer).WithRoleArn(role).
		WithOIDCTokenFilePath(path).WithSTSEndpoint(endpoint).WithRoleSessionName("openshift-ccm").Build()
	if err != nil {
		return nil, errIdentity
	}
	return &workloadCredentials{source: provider}, nil
}
