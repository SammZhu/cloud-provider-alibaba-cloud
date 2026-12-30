# OpenShift P2.9 candidate

This change targets the installer fork’s apsara-response-shapes branch at 2d9b5dc04. Existing pinned deployments keep their original binary until an independently verified image is selected. From the repository root with Go 1.25+, a C compiler and ansible-core 2.18, run

```sh
ansible-playbook -i localhost, ansible/verify-oidc.yml
```

The test uses synthetic projected files and a loopback TLS service. It checks concurrent refresh for both client families and sanitization on failure. Building the manager does not publish an image.

Use [the installer CCM playbook guide](https://github.com/SammZhu/alibaba-openshift/blob/1f430f3ac4afe1b0d1b2d155f0ac80b79ca737dd/docs/OIDC-CCM.md) for an existing public installation after separately reviewing and pinning a candidate image. The stock release has no such guarantee.

In pkg/provider/alibaba/base/clientMgr.go the default chain remains addon token, configured UID with keys (service role), static keys or instance role. CCM_CREDENTIAL_MODE=oidc or either OIDC input selects strict workload auth. The installer projects sts.aliyuncs.com at /var/run/oidc/token and supplies ALIBABA_CLOUD_OIDC_TOKEN_FILE, ALIBABA_CLOUD_OIDC_PROVIDER_ARN, ALIBABA_CLOUD_ROLE_ARN and matching ALIBABA_CLOUD_STS_REGION and ALIBABA_CLOUD_STS_ENDPOINT. Use the P2 cluster provider and its dedicated CCM role. No extra keys, addon file, HTTP or custom service endpoints are supported in this mode.

Initial exchange precedes client setup. Both SDK generations sign through one synchronized provider in oidc.go. The vendored provider reads the rotated file on demand near expiry. Exchange failure returns a fixed error without falling back to instance credentials. Resource metadata lookup remains separate. Do not enable SDK request tracing or export token files, STS responses or authorization headers. Verify expiry rollover, reconciliation and legacy recovery in a disposable environment before rollout.
