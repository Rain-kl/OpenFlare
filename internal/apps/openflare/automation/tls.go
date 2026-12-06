// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
)

// CertificateDetail exposes certificate metadata without PEM or private key material.
type CertificateDetail struct {
	CertificateID string    `json:"certificate_id"`
	Name          string    `json:"name"`
	Provider      string    `json:"provider"`
	PrimaryDomain string    `json:"primary_domain"`
	OtherDomains  string    `json:"other_domains"`
	Remark        string    `json:"remark"`
	AcmeAccountID string    `json:"acme_account_id,omitempty"`
	DNSAccountID  string    `json:"dns_account_id,omitempty"`
	KeyAlgorithm  string    `json:"key_algorithm,omitempty"`
	AutoRenew     bool      `json:"auto_renew"`
	DisableCNAME  bool      `json:"disable_cname"`
	SkipDNS       bool      `json:"skip_dns"`
	Status        string    `json:"status"`
	ApplyMessage  string    `json:"apply_message,omitempty"`
	NotBefore     time.Time `json:"not_before"`
	NotAfter      time.Time `json:"not_after"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// CertificateWriteResult confirms certificate metadata stored on the controller.
type CertificateWriteResult struct {
	Certificate CertificateDetail `json:"certificate"`
	State       string            `json:"state"`
}

// CertificateDeleted confirms removal of a TLS certificate.
type CertificateDeleted struct {
	CertificateID string `json:"certificate_id"`
	State         string `json:"state"`
}

// CertificateManualBody provides PEM material for creating or replacing a manual TLS certificate.
type CertificateManualBody struct {
	// Unique certificate display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// X.509 certificate chain in PEM format.
	CertPEM string `json:"cert_pem" binding:"required" minLength:"1" maxLength:"65536"`
	// Matching private key in PEM format (write-only; never returned by tools).
	KeyPEM string `json:"key_pem" binding:"required" minLength:"1" maxLength:"65536"`
	// Optional operator note.
	Remark string `json:"remark" maxLength:"500"`
}

// CertificateACMEBody defines parameters for issuing or updating an ACME certificate.
type CertificateACMEBody struct {
	// Unique certificate display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Primary domain covered by the certificate.
	PrimaryDomain string `json:"primary_domain" binding:"required" minLength:"1" maxLength:"253"`
	// Comma-separated additional SAN domains or wildcards.
	OtherDomains string `json:"other_domains" maxLength:"2048"`
	// Optional DNS account record ID from openflare_dns_account_list for DNS-01 validation.
	DNSAccountID string `json:"dns_account_id"`
	// Optional ACME account record ID; omit to use the default ACME account.
	AcmeAccountID string `json:"acme_account_id"`
	// Key algorithm such as EC256, EC384, RSA2048, or RSA4096.
	KeyAlgorithm string `json:"key_algorithm" maxLength:"32"`
	// Whether automatic renewal is enabled.
	AutoRenew bool `json:"auto_renew"`
	// Disable CNAME delegation fallback during DNS-01 challenges.
	DisableCNAME bool `json:"disable_cname"`
	// Skip local DNS propagation checks before ACME verification.
	SkipDNS bool `json:"skip_dns"`
	// Primary DNS resolver override for propagation checks.
	DNS1 string `json:"dns1" maxLength:"128"`
	// Secondary DNS resolver override for propagation checks.
	DNS2 string `json:"dns2" maxLength:"128"`
	// Optional operator note.
	Remark string `json:"remark" maxLength:"500"`
}

// AcmeAccountSummary exposes non-secret default ACME account metadata.
type AcmeAccountSummary struct {
	AccountID string    `json:"account_id"`
	Email     string    `json:"email"`
	URL       string    `json:"url"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// DNSAccountSummary exposes DNS provider account metadata without credentials.
type DNSAccountSummary struct {
	DNSAccountID       string     `json:"dns_account_id"`
	Name               string     `json:"name"`
	Type               string     `json:"type"`
	Domains            []string   `json:"domains"`
	VerificationStatus string     `json:"verification_status"`
	LastCheckedAt      *time.Time `json:"last_checked_at,omitempty"`
	CreatedAt          time.Time  `json:"created_at"`
	UpdatedAt          time.Time  `json:"updated_at"`
}

// DNSAccountList wraps configured DNS provider accounts.
type DNSAccountList struct {
	Results []DNSAccountSummary `json:"results"`
}

// DNSAccountDomains lists authorized domains visible to one DNS provider account.
type DNSAccountDomains struct {
	DNSAccountID string   `json:"dns_account_id"`
	Domains      []string `json:"domains"`
}

// DNSAccountWriteResult confirms a saved or refreshed DNS account.
type DNSAccountWriteResult struct {
	Account DNSAccountSummary `json:"account"`
	State   string            `json:"state"`
}

// DNSAccountDeleted confirms removal of a DNS provider account.
type DNSAccountDeleted struct {
	DNSAccountID string `json:"dns_account_id"`
	State        string `json:"state"`
}

// DNSAccountBody defines fields for creating or updating a DNS provider account.
type DNSAccountBody struct {
	// Unique display name for the DNS account.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Provider identifier (immutable on update), such as cloudflare, alidns, or dnspod.
	Type string `json:"type" binding:"required" minLength:"1" maxLength:"64"`
	// Provider credential fields as a JSON object (write-only; never returned by tools).
	Authorization map[string]string `json:"authorization" binding:"required"`
}

func registerTLSBindings(handlers map[string]operationFunc) {
	handlers["openflare_certificate_get"] = getCertificate
	handlers["openflare_certificate_create"] = createCertificate
	handlers["openflare_certificate_update"] = updateCertificate
	handlers["openflare_certificate_apply"] = applyCertificate
	handlers["openflare_certificate_update_acme"] = updateACMECertificate
	handlers["openflare_certificate_convert_acme"] = convertCertificateToACME
	handlers["openflare_certificate_renew"] = renewCertificate
	handlers["openflare_certificate_rotate_revoke"] = rotateRevokeCertificate
	handlers["openflare_certificate_delete"] = deleteCertificate
	handlers["openflare_acme_account_get"] = getDefaultAcmeAccount
	handlers["openflare_dns_account_list"] = listDNSAccounts
	handlers["openflare_dns_account_create"] = createDNSAccount
	handlers["openflare_dns_account_update"] = updateDNSAccount
	handlers["openflare_dns_account_delete"] = deleteDNSAccount
	handlers["openflare_dns_account_domains"] = listDNSAccountDomains
	handlers["openflare_dns_account_refresh"] = refreshDNSAccount
}

func summarizeCertificateDetail(item *cpcert.TLSCertificate) CertificateDetail {
	detail := CertificateDetail{
		CertificateID: decimalID(item.ID), Name: item.Name, Provider: item.Provider,
		PrimaryDomain: item.PrimaryDomain, OtherDomains: item.OtherDomains, Remark: item.Remark,
		KeyAlgorithm: item.KeyAlgorithm, AutoRenew: item.AutoRenew, DisableCNAME: item.DisableCNAME,
		SkipDNS: item.SkipDNS, Status: item.ApplyStatus, ApplyMessage: item.ApplyMessage,
		NotBefore: item.NotBefore, NotAfter: item.NotAfter, CreatedAt: item.CreatedAt, UpdatedAt: item.UpdatedAt,
	}
	if item.AcmeAccountID > 0 {
		detail.AcmeAccountID = decimalID(item.AcmeAccountID)
	}
	if item.DNSAccountID > 0 {
		detail.DNSAccountID = decimalID(item.DNSAccountID)
	}
	return detail
}

func summarizeDNSAccount(view dnsaccount.View) DNSAccountSummary {
	domains := make([]string, 0, len(view.Scopes))
	for _, scope := range view.Scopes {
		domains = append(domains, scope.Name)
	}
	return DNSAccountSummary{
		DNSAccountID: decimalID(view.ID), Name: view.Name, Type: view.Type, Domains: domains,
		VerificationStatus: view.VerificationStatus, LastCheckedAt: view.LastCheckedAt,
		CreatedAt: view.CreatedAt, UpdatedAt: view.UpdatedAt,
	}
}

func mapACMEBody(input map[string]string, body CertificateACMEBody) (tls.ApplyInput, *operationError) {
	dnsID, err := optionalRecordID(input, "dns_account_id")
	if err != nil {
		return tls.ApplyInput{}, invalidArguments(err)
	}
	acmeID, err := optionalRecordID(input, "acme_account_id")
	if err != nil {
		return tls.ApplyInput{}, invalidArguments(err)
	}
	out := tls.ApplyInput{
		Name: body.Name, Remark: body.Remark, KeyAlgorithm: body.KeyAlgorithm,
		AutoRenew: body.AutoRenew, PrimaryDomain: body.PrimaryDomain, OtherDomains: body.OtherDomains,
		DisableCNAME: body.DisableCNAME, SkipDNS: body.SkipDNS, DNS1: body.DNS1, DNS2: body.DNS2,
	}
	if dnsID != nil {
		out.DNSAccountID = *dnsID
	}
	if acmeID != nil {
		out.AcmeAccountID = *acmeID
	}
	return out, nil
}

// @ID openflare_certificate_get
// @Summary Get metadata for one TLS certificate
// @Description Return certificate status, domains, validity timestamps, and ACME configuration without private key or PEM content.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "Certificate record ID from openflare_certificate_list"
// @Success 200 {object} OperationResponse{data=CertificateDetail}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"certificate get","scope":"sites:read","effect":"read","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id} [get]
func getCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.GetCertificate(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "get certificate", err)
	}
	return summarizeCertificateDetail(item), nil
}

// @ID openflare_certificate_create
// @Summary Create a manual TLS certificate from PEM text
// @Description Store a manual X.509 certificate chain and private key on the controller. The private key is sealed and never returned by tools.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CertificateManualBody true "Manual certificate PEM material"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate create","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/certificates [post]
func createCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CertificateManualBody
	if err := decodeBodyFields("openflare_certificate_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.CreateCertificate(ctx, tls.CertificateInput{Name: body.Name, CertPEM: body.CertPEM, KeyPEM: body.KeyPEM, Remark: body.Remark})
	if err != nil {
		return nil, resourceFailure(ctx, "create certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_update
// @Summary Replace PEM material of an existing TLS certificate
// @Description Replace the certificate name, PEM chain, private key, and remark for an existing certificate record.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "Certificate record ID from openflare_certificate_list"
// @Param body body CertificateManualBody true "Replacement PEM material"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate update","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id} [patch]
func updateCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CertificateManualBody
	if err := decodeBodyFields("openflare_certificate_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.UpdateCertificate(ctx, id, tls.CertificateInput{Name: body.Name, CertPEM: body.CertPEM, KeyPEM: body.KeyPEM, Remark: body.Remark})
	if err != nil {
		return nil, resourceFailure(ctx, "update certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_apply
// @Summary Issue a new ACME TLS certificate asynchronously
// @Description Create an ACME certificate request and start asynchronous issuance. Poll openflare_certificate_get to observe status transitions.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CertificateACMEBody true "ACME issuance settings"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate apply","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/certificates/apply [post]
func applyCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CertificateACMEBody
	if err := decodeBodyFields("openflare_certificate_apply", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, failure := mapACMEBody(input, body)
	if failure != nil {
		return nil, failure
	}
	item, err := tls.ApplyCertificate(ctx, req)
	if err != nil {
		return nil, resourceFailure(ctx, "apply certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_update_acme
// @Summary Update and reissue an ACME TLS certificate
// @Description Update domain or DNS-01 parameters of an existing ACME certificate and trigger asynchronous re-issuance.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "ACME certificate record ID from openflare_certificate_list"
// @Param body body CertificateACMEBody true "Updated ACME settings"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate update-acme","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id}/acme [patch]
func updateACMECertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CertificateACMEBody
	if err := decodeBodyFields("openflare_certificate_update_acme", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, failure := mapACMEBody(input, body)
	if failure != nil {
		return nil, failure
	}
	item, err := tls.UpdateACMECertificate(ctx, id, req)
	if err != nil {
		return nil, resourceFailure(ctx, "update ACME certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_convert_acme
// @Summary Convert an uploaded certificate to ACME management
// @Description Convert an uploaded manual certificate to ACME automated issuance using the provided DNS-01 parameters.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "Uploaded certificate record ID from openflare_certificate_list"
// @Param body body CertificateACMEBody true "Target ACME settings"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate convert-acme","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id}/convert-acme [post]
func convertCertificateToACME(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body CertificateACMEBody
	if err := decodeBodyFields("openflare_certificate_convert_acme", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, failure := mapACMEBody(input, body)
	if failure != nil {
		return nil, failure
	}
	item, err := tls.ConvertCertificateToACME(ctx, id, req)
	if err != nil {
		return nil, resourceFailure(ctx, "convert certificate to ACME", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_renew
// @Summary Queue renewal for an ACME TLS certificate
// @Description Dispatch an asynchronous ACME renewal task for the selected ACME certificate.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "ACME certificate record ID from openflare_certificate_list"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate renew","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id}/renew [post]
func renewCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.RenewCertificate(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "renew certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_rotate_revoke
// @Summary Rotate key and revoke a compromised ACME certificate
// @Description Re-key, reissue, and revoke the previous compromised ACME certificate asynchronously.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "ACME certificate record ID from openflare_certificate_list"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate rotate-revoke","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id}/rotate-revoke [post]
func rotateRevokeCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.RotateCompromisedCertificate(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "rotate and revoke certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_delete
// @Summary Delete an unused TLS certificate
// @Description Delete a TLS certificate record. Fails with conflict if any domain binding still references it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param certificate_id path string true "Certificate record ID from openflare_certificate_list"
// @Success 200 {object} OperationResponse{data=CertificateDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate delete","scope":"sites:write","effect":"write","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates/{certificate_id} [delete]
func deleteCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "certificate_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := tls.DeleteCertificate(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete certificate", err)
	}
	return CertificateDeleted{CertificateID: decimalID(id), State: savedState}, nil
}

// @ID openflare_acme_account_get
// @Summary Get default ACME account metadata
// @Description Return non-secret metadata for the controller's default ACME account without its private key.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=AcmeAccountSummary}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"acme-account get","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/acme-accounts/default [get]
func getDefaultAcmeAccount(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	acc, err := tls.GetDefaultAcmeAccount(ctx)
	if err != nil {
		return nil, resourceFailure(ctx, "get default ACME account", err)
	}
	return AcmeAccountSummary{
		AccountID: decimalID(acc.ID), Email: acc.Email, URL: acc.URL,
		CreatedAt: acc.CreatedAt, UpdatedAt: acc.UpdatedAt,
	}, nil
}

// @ID openflare_dns_account_list
// @Summary List DNS provider accounts
// @Description Return configured DNS provider accounts, authorized domains, and verification status without credentials.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Success 200 {object} OperationResponse{data=DNSAccountList}
// @Failure 401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"dns-account list","scope":"sites:read","effect":"read"}
// @Router /api/v1/automation/dns-accounts [get]
func listDNSAccounts(ctx context.Context, _ identity, _ map[string]string) (any, *operationError) {
	items, err := dnsaccount.List(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list DNS accounts", err)
	}
	results := make([]DNSAccountSummary, 0, len(items))
	for _, item := range items {
		results = append(results, summarizeDNSAccount(item))
	}
	return DNSAccountList{Results: results}, nil
}

// @ID openflare_dns_account_create
// @Summary Create and verify a DNS provider account
// @Description Save a DNS provider credential (write-only) and verify authorized zones. Credentials are never returned by tools.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body DNSAccountBody true "DNS provider account credentials"
// @Success 200 {object} OperationResponse{data=DNSAccountWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"dns-account create","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/dns-accounts [post]
func createDNSAccount(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body DNSAccountBody
	if err := decodeBodyFields("openflare_dns_account_create", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	authJSON, err := json.Marshal(body.Authorization)
	if err != nil {
		return nil, invalidArguments(err)
	}
	created, err := dnsaccount.Create(ctx, dnsaccount.Input{Name: body.Name, Type: body.Type, Authorization: string(authJSON)})
	if err != nil {
		return nil, resourceFailure(ctx, "create DNS account", err)
	}
	return DNSAccountWriteResult{Account: summarizeDNSAccount(*created), State: savedState}, nil
}

// @ID openflare_dns_account_update
// @Summary Update and re-verify a DNS provider account
// @Description Update the display name and credentials of a DNS provider account without changing its provider type.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param dns_account_id path string true "DNS account ID from openflare_dns_account_list"
// @Param body body DNSAccountBody true "Updated DNS provider credentials"
// @Success 200 {object} OperationResponse{data=DNSAccountWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"dns-account update","scope":"sites:write","effect":"write","parameters":{"dns_account_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/dns-accounts/{dns_account_id} [patch]
func updateDNSAccount(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "dns_account_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	var body DNSAccountBody
	if err := decodeBodyFields("openflare_dns_account_update", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	authJSON, err := json.Marshal(body.Authorization)
	if err != nil {
		return nil, invalidArguments(err)
	}
	updated, err := dnsaccount.Update(ctx, id, dnsaccount.Input{Name: body.Name, Type: body.Type, Authorization: string(authJSON)})
	if err != nil {
		return nil, resourceFailure(ctx, "update DNS account", err)
	}
	return DNSAccountWriteResult{Account: summarizeDNSAccount(*updated), State: savedState}, nil
}

// @ID openflare_dns_account_delete
// @Summary Delete an unused DNS provider account
// @Description Remove a DNS provider account when no certificates or DNS pointing records depend on it.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param dns_account_id path string true "DNS account ID from openflare_dns_account_list"
// @Success 200 {object} OperationResponse{data=DNSAccountDeleted}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"dns-account delete","scope":"sites:write","effect":"write","parameters":{"dns_account_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/dns-accounts/{dns_account_id} [delete]
func deleteDNSAccount(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "dns_account_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := tls.DeleteDNSAccount(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete DNS account", err)
	}
	return DNSAccountDeleted{DNSAccountID: decimalID(id), State: savedState}, nil
}

// @ID openflare_dns_account_domains
// @Summary List authorized domains for a DNS account
// @Description Return domain scopes visible to the specified DNS provider account.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param dns_account_id path string true "DNS account ID from openflare_dns_account_list"
// @Success 200 {object} OperationResponse{data=DNSAccountDomains}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"dns-account domains","scope":"sites:read","effect":"read","parameters":{"dns_account_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/dns-accounts/{dns_account_id}/domains [get]
func listDNSAccountDomains(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "dns_account_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	domains, err := dnsaccount.ListDomains(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "list DNS account domains", err)
	}
	return DNSAccountDomains{DNSAccountID: decimalID(id), Domains: domains}, nil
}

// @ID openflare_dns_account_refresh
// @Summary Refresh authorized zones for a DNS account
// @Description Probe the DNS provider API and refresh the cached list of authorized zones and verification status.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param dns_account_id path string true "DNS account ID from openflare_dns_account_list"
// @Success 200 {object} OperationResponse{data=DNSAccountWriteResult}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"dns-account refresh","scope":"sites:write","effect":"write","parameters":{"dns_account_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/dns-accounts/{dns_account_id}/refresh [post]
func refreshDNSAccount(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	id, err := recordID(input, "dns_account_id")
	if err != nil {
		return nil, invalidArguments(err)
	}
	refreshed, err := dnsaccount.Refresh(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "refresh DNS account", err)
	}
	return DNSAccountWriteResult{Account: summarizeDNSAccount(*refreshed), State: savedState}, nil
}
