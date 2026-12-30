package base

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aliyun/alibaba-cloud-sdk-go/sdk/auth"
	cfg "k8s.io/cloud-provider-alibaba-cloud/pkg/config"
)

func TestOIDCRefreshBothSDKs(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != "POST" || r.URL.Query().Get("Action") != "AssumeRoleWithOIDC" || r.URL.Query().Has("OIDCToken") ||
			r.PostFormValue("RoleArn") != "role" || r.PostFormValue("OIDCProviderArn") != "issuer" || r.PostFormValue("RoleSessionName") != "openshift-ccm" {
			t.Error("bad exchange")
			w.WriteHeader(400)
			return
		}
		token := r.PostFormValue("OIDCToken")
		if token == "deny" {
			http.Error(w, "sensitive-sentinel", 403)
			return
		}
		if (n == 1 && token != "first") || (n > 1 && token != "rotated") {
			t.Error("stale projection")
		}
		expiry := time.Now().Add(time.Minute)
		if token == "rotated" {
			expiry = time.Now().Add(time.Hour)
		}
		json.NewEncoder(w).Encode(map[string]any{"Credentials": map[string]string{"AccessKeyId": "fixture", "AccessKeySecret": "fixture", "SecurityToken": token, "Expiration": expiry.UTC().Format(time.RFC3339)}})
	}))
	defer server.Close()
	old := http.DefaultTransport
	http.DefaultTransport = server.Client().Transport
	defer func() { http.DefaultTransport = old }()
	path := t.TempDir() + "/token"
	write := func(s string) {
		if os.WriteFile(path, []byte(s), 0600) != nil {
			t.Fatal("write fixture")
		}
	}
	build := func() *workloadCredentials {
		p, err := newWorkloadProvider("issuer", "role", path, strings.TrimPrefix(server.URL, "https://"))
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	write("first")
	p := build()
	v1, err := auth.ToCredentialsProvider(legacyAdapter{p})
	if err != nil {
		t.Fatal("legacy adapter")
	}
	first, err := v1.GetCredentials()
	if err != nil || first.SecurityToken != "first" {
		t.Fatal("initial exchange")
	}
	write("rotated")
	v2 := p.openAPI("cn-wulanchabu", "vpc").Credential
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				c, err := v2.GetCredential()
				if err != nil || c == nil || *c.SecurityToken != "rotated" {
					t.Error("OpenAPI refresh")
				}
			} else {
				c, err := v1.GetCredentials()
				if err != nil || c == nil || c.SecurityToken != "rotated" {
					t.Error("legacy refresh")
				}
			}
		}(i)
	}
	wg.Wait()
	if calls.Load() != 2 {
		t.Fatal("unexpected exchange count")
	}
	write("deny")
	if c, err := build().GetCredentials(); err != errExchange || c != nil {
		t.Fatal("failed to redact denial")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal("fixture cleanup")
	}
	if c, err := build().GetCredentials(); err != errExchange || c != nil {
		t.Fatal("missing token accepted")
	}
}

func TestOIDCSelection(t *testing.T) {
	old := cfg.CloudCFG
	cfg.CloudCFG = &cfg.CloudConfig{}
	defer func() { cfg.CloudCFG = old }()
	for _, key := range []string{"CCM_CREDENTIAL_MODE", "ALIBABA_CLOUD_OIDC_PROVIDER_ARN", "ALIBABA_CLOUD_OIDC_TOKEN_FILE", AccessKeyID, AccessKeySecret, "ALIBABA_CLOUD_ACCESS_KEY_ID", "ALIBABA_CLOUD_ACCESS_KEY_SECRET", "ALIBABA_CLOUD_SECURITY_TOKEN", "ALIBABA_CLOUD_CREDENTIALS_URI", "ALICLOUD_CLIENT_SCHEME", "ECS_ENDPOINT", "VPC_ENDPOINT", "SLB_ENDPOINT", "NLB_ENDPOINT", "EFLO_CONTROLLER_ENDPOINT"} {
		t.Setenv(key, "")
		os.Unsetenv(key)
	}
	mgr := &ClientMgr{}
	if p, e := workloadProvider(); p != nil || e != nil {
		t.Fatal("implicit opt in")
	}
	if _, ok := mgr.GetTokenAuth().(*RamRoleToken); !ok {
		t.Fatal("legacy metadata")
	}
	t.Setenv(AccessKeyID, "fixture")
	t.Setenv(AccessKeySecret, "fixture")
	if _, ok := mgr.GetTokenAuth().(*AkAuthToken); !ok {
		t.Fatal("legacy AK")
	}
	g := &cfg.CloudCFG.Global
	g.AccessKeyID, g.AccessKeySecret, g.UID = "fixture", "fixture", "fixture"
	if _, ok := mgr.GetTokenAuth().(*ServiceToken); !ok {
		t.Fatal("legacy service token")
	}
	t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", "")
	reject := func() {
		if p, e := workloadProvider(); p != nil || e != errIdentity {
			t.Fatal("invalid configuration accepted")
		}
	}
	reject()
	t.Setenv("CCM_CREDENTIAL_MODE", "oidc")
	t.Setenv("ALIBABA_CLOUD_OIDC_TOKEN_FILE", "/var/run/oidc/token")
	const root = "acs:ram::1234567890123456:"
	const prefix = "ocp-11111111-1111-1111-1111-111111111111"
	t.Setenv("ALIBABA_CLOUD_OIDC_PROVIDER_ARN", root+"oidc-provider/"+prefix)
	t.Setenv("ALIBABA_CLOUD_ROLE_ARN", root+"role/"+prefix+"-p2-ccm")
	t.Setenv("ALIBABA_CLOUD_STS_REGION", "cn-wulanchabu")
	t.Setenv("ALIBABA_CLOUD_STS_ENDPOINT", "sts.cn-wulanchabu.aliyuncs.com")
	reject()
	g.AccessKeyID, g.AccessKeySecret, g.UID = "", "", ""
	reject()
	os.Unsetenv(AccessKeyID)
	os.Unsetenv(AccessKeySecret)
	if p, e := workloadProvider(); p == nil || e != nil {
		t.Fatal("valid OIDC rejected")
	}
	t.Setenv("ALIBABA_CLOUD_STS_ENDPOINT", "sts-vpc.cn-wulanchabu.aliyuncs.com")
	if p, e := workloadProvider(); p == nil || e != nil {
		t.Fatal("VPC STS rejected")
	}
	t.Setenv("ALIBABA_CLOUD_STS_ENDPOINT", "sts.other.example")
	reject()
}
