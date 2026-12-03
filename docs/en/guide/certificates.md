# TLS certificates and auto-renewal

Import existing PEM certificates or automate single-domain and wildcard issuance via ACME DNS-01.

## Option 1: Import a PEM certificate

1. Open **Websites** > **TLS Certificates** and click **Import Certificate**.
2. Enter a name, PEM certificate chain (`-----BEGIN CERTIFICATE-----`), and private key (`-----BEGIN PRIVATE KEY-----` or `RSA PRIVATE KEY`), then save.

## Option 2: Automated ACME DNS-01 issuance

OpenFlare renews managed certificates automatically 7 days before expiration.

1. **Add a DNS account**: Open **DNS** > **DNS Accounts**, click **Add account**, select your provider (Cloudflare Token with `Zone:Zone:Read` + `Zone:DNS:Edit`, Alibaba Cloud DNS, or Tencent Cloud DNSPod), and save.
2. **Verify scopes**: Confirm **Verification status** shows **API available** and inspect visible zones (refresh scopes from the actions menu when needed).

![DNS Accounts verification status and zone scope](../../assets/images/dns-accounts.png)

3. **Request a certificate**. Open **Websites** > **TLS Certificates**, click **Apply for certificate**, and select a **DNS provider account**. OpenFlare retrieves the current domain list from the provider. Select `example.com` to preview coverage for `example.com` and `*.example.com`. Click **Request wildcard certificate** to submit the request. The certificate is named `example.com`.

Select **Enter domains manually** if the list fails to load, the domain is missing, or you need a custom set of names. Enter the primary domain and any other domains, one per line. The certificate uses the primary domain as its name and uses the selected DNS account for DNS-01 validation. **Advanced options** contains the key algorithm, remark, and DNS validation settings.

Monitor issuance progress under **Admin** > **Task Management**.
