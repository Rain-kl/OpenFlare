// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package automation

import (
	"context"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/tls"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
)

// CertificateSummary exposes certificate metadata without PEM data or keys.
type CertificateSummary struct {
	CertificateID string    `json:"certificate_id"`
	Name          string    `json:"name"`
	PrimaryDomain string    `json:"primary_domain"`
	OtherDomains  string    `json:"other_domains"`
	NotAfter      time.Time `json:"not_after"`
	Status        string    `json:"status"`
}

// CertificateDetail exposes full certificate metadata without PEM or private key material.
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

// CertificateList contains selectable certificate references and optional single-record detail.
type CertificateList struct {
	Results []CertificateSummary `json:"results"`
	Detail  *CertificateDetail   `json:"detail,omitempty"`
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
	// Optional decimal certificate ID; omit to create a new certificate or supply to replace PEM material.
	CertificateID string `json:"certificate_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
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
	// Optional decimal certificate ID; omit to issue a new ACME certificate or supply to update and reissue an existing ACME certificate.
	CertificateID string `json:"certificate_id,omitempty" pattern:"^[1-9][0-9]{0,18}$"`
	// Unique certificate display name.
	Name string `json:"name" binding:"required" minLength:"1" maxLength:"128"`
	// Primary domain covered by the certificate.
	PrimaryDomain string `json:"primary_domain" binding:"required" minLength:"1" maxLength:"253"`
	// Comma-separated additional SAN domains or wildcards.
	OtherDomains string `json:"other_domains" maxLength:"2048"`
	// Optional DNS account record ID from openflare_dns_account_list for DNS-01 validation.
	DNSAccountID string `json:"dns_account_id" pattern:"^[1-9][0-9]{0,18}$"`
	// Optional ACME account record ID; omit to use the default ACME account.
	AcmeAccountID string `json:"acme_account_id" pattern:"^[1-9][0-9]{0,18}$"`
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

func registerTLSBindings(handlers map[string]operationFunc) {
	handlers["openflare_certificate_list"] = listCertificates
	handlers["openflare_certificate_manual"] = saveManualCertificate
	handlers["openflare_certificate_acme"] = saveACMECertificate
	handlers["openflare_certificate_renew"] = renewCertificate
	handlers["openflare_certificate_delete"] = deleteCertificate
	handlers["openflare_dns_account_list"] = listDNSAccounts
}

func summarizeCertificateSummary(item cpcert.TLSCertificate) CertificateSummary {
	return CertificateSummary{
		CertificateID: decimalID(item.ID),
		Name:          item.Name,
		PrimaryDomain: item.PrimaryDomain,
		OtherDomains:  item.OtherDomains,
		NotAfter:      item.NotAfter,
		Status:        item.ApplyStatus,
	}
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

func mapACMEBody(body CertificateACMEBody) (tls.ApplyInput, *operationError) {
	idInput := map[string]string{
		"dns_account_id":  body.DNSAccountID,
		"acme_account_id": body.AcmeAccountID,
	}
	dnsID, err := optionalRecordID(idInput, "dns_account_id")
	if err != nil {
		return tls.ApplyInput{}, invalidArguments(err)
	}
	acmeID, err := optionalRecordID(idInput, "acme_account_id")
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

// @ID openflare_certificate_list
// @Summary List existing TLS certificates or inspect one certificate
// @Description Return certificate IDs, configured hostnames, expiration and issuance status, or pass certificate_id for full metadata without private keys or PEM material.
// @Tags automation
// @Produce json
// @Security AutomationBearer
// @Param certificate_id query string false "Optional certificate record ID to include full certificate detail"
// @Success 200 {object} OperationResponse{data=CertificateList}
// @Failure 400,401,403,404,500 {object} OperationResponse
// @x-automation {"cli":"certificate list","scope":"sites:read","effect":"read","parameters":{"certificate_id":{"pattern":"^[1-9][0-9]{0,18}$"}}}
// @Router /api/v1/automation/certificates [get]
func listCertificates(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	certID, err := optionalRecordID(input, paramCertificateID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	if certID != nil {
		item, err := tls.GetCertificate(ctx, *certID)
		if err != nil {
			return nil, resourceFailure(ctx, "get certificate", err)
		}
		detail := summarizeCertificateDetail(item)
		return CertificateList{Results: []CertificateSummary{summarizeCertificateSummary(*item)}, Detail: &detail}, nil
	}
	items, err := cpcert.ListCertificates(ctx)
	if err != nil {
		return nil, operationFailed(ctx, "list certificates", err)
	}
	result := CertificateList{Results: make([]CertificateSummary, 0, len(items))}
	for _, item := range items {
		result.Results = append(result.Results, summarizeCertificateSummary(item))
	}
	return result, nil
}

// @ID openflare_certificate_manual
// @Summary Create or update a manual TLS certificate from PEM text
// @Description Store a manual X.509 certificate chain and private key on the controller, or supply certificate_id to replace PEM material of an existing certificate. Private keys are sealed and never returned by tools.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CertificateManualBody true "Manual certificate PEM material"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate manual","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/certificates/manual [post]
func saveManualCertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CertificateManualBody
	if err := decodeBodyFields("openflare_certificate_manual", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	certInput := tls.CertificateInput{Name: body.Name, CertPEM: body.CertPEM, KeyPEM: body.KeyPEM, Remark: body.Remark}
	var item *cpcert.TLSCertificate
	var err error
	if body.CertificateID != "" {
		id, parseErr := parseBodyID(body.CertificateID, paramCertificateID)
		if parseErr != nil {
			return nil, invalidArguments(parseErr)
		}
		item, err = tls.UpdateCertificate(ctx, id, certInput)
	} else {
		item, err = tls.CreateCertificate(ctx, certInput)
	}
	if err != nil {
		return nil, resourceFailure(ctx, "save manual certificate", err)
	}
	return CertificateWriteResult{Certificate: summarizeCertificateDetail(item), State: savedState}, nil
}

// @ID openflare_certificate_acme
// @Summary Issue or update an ACME TLS certificate asynchronously
// @Description Create an ACME certificate request and start asynchronous issuance, or supply certificate_id to update and reissue an existing ACME certificate. Poll openflare_certificate_list with certificate_id to observe status transitions.
// @Tags automation
// @Accept json
// @Produce json
// @Security AutomationBearer
// @Param body body CertificateACMEBody true "ACME issuance or update settings"
// @Success 200 {object} OperationResponse{data=CertificateWriteResult}
// @Failure 400,401,403,404,409,500 {object} OperationResponse
// @x-automation {"cli":"certificate acme","scope":"sites:write","effect":"write"}
// @Router /api/v1/automation/certificates/acme [post]
func saveACMECertificate(ctx context.Context, _ identity, input map[string]string) (any, *operationError) {
	var body CertificateACMEBody
	if err := decodeBodyFields("openflare_certificate_acme", input, &body); err != nil {
		return nil, invalidArguments(err)
	}
	req, failure := mapACMEBody(body)
	if failure != nil {
		return nil, failure
	}
	var item *cpcert.TLSCertificate
	var err error
	if body.CertificateID != "" {
		id, parseErr := parseBodyID(body.CertificateID, paramCertificateID)
		if parseErr != nil {
			return nil, invalidArguments(parseErr)
		}
		item, err = tls.UpdateACMECertificate(ctx, id, req)
	} else {
		item, err = tls.ApplyCertificate(ctx, req)
	}
	if err != nil {
		return nil, resourceFailure(ctx, "save ACME certificate", err)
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
	id, err := recordID(input, paramCertificateID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	item, err := tls.RenewCertificate(ctx, id)
	if err != nil {
		return nil, resourceFailure(ctx, "renew certificate", err)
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
	id, err := recordID(input, paramCertificateID)
	if err != nil {
		return nil, invalidArguments(err)
	}
	if err := tls.DeleteCertificate(ctx, id); err != nil {
		return nil, resourceFailure(ctx, "delete certificate", err)
	}
	return CertificateDeleted{CertificateID: decimalID(id), State: savedState}, nil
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
