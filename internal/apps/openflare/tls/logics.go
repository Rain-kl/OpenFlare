// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package tls

import (
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"mime/multipart"
	"strings"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	cpcert "github.com/Rain-kl/OpenFlare/internal/controlplane/certificate"
	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"
	"github.com/Rain-kl/OpenFlare/internal/controlplane/orchestrator"
	cpsite "github.com/Rain-kl/OpenFlare/internal/controlplane/site"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/infra/task"
	"github.com/Rain-kl/OpenFlare/pkg/logger"
)

// CertificateInput TLS 证书创建/更新请求。
type CertificateInput struct {
	Name    string `json:"name"`
	CertPEM string `json:"cert_pem"`
	KeyPEM  string `json:"key_pem"`
	Remark  string `json:"remark"`
}

// CertificateContent TLS 证书 PEM 内容（仅 /content 端点返回）。
type CertificateContent struct {
	ID            uint   `json:"id"`
	Name          string `json:"name"`
	CertPEM       string `json:"cert_pem"`
	KeyPEM        string `json:"key_pem"`
	Remark        string `json:"remark"`
	Provider      string `json:"provider"`
	AcmeAccountID uint   `json:"acme_account_id"`
	DNSAccountID  uint   `json:"dns_account_id"`
	KeyAlgorithm  string `json:"key_algorithm"`
	AutoRenew     bool   `json:"auto_renew"`
	PrimaryDomain string `json:"primary_domain"`
	OtherDomains  string `json:"other_domains"`
	DisableCNAME  bool   `json:"disable_cname"`
	SkipDNS       bool   `json:"skip_dns"`
	DNS1          string `json:"dns1"`
	DNS2          string `json:"dns2"`
	ApplyStatus   string `json:"apply_status"`
	ApplyMessage  string `json:"apply_message"`
}

// ApplyInput ACME 证书申请/更新请求。
type ApplyInput struct {
	Name          string `json:"name"`
	Remark        string `json:"remark"`
	AcmeAccountID uint   `json:"acme_account_id"`
	DNSAccountID  uint   `json:"dns_account_id"`
	KeyAlgorithm  string `json:"key_algorithm"`
	AutoRenew     bool   `json:"auto_renew"`
	PrimaryDomain string `json:"primary_domain"`
	OtherDomains  string `json:"other_domains"`
	DisableCNAME  bool   `json:"disable_cname"`
	SkipDNS       bool   `json:"skip_dns"`
	DNS1          string `json:"dns1"`
	DNS2          string `json:"dns2"`
}

// AutoRenewInput 切换 ACME 证书自动续期开关请求。
type AutoRenewInput struct {
	AutoRenew bool `json:"auto_renew"`
}

// CertificateView is a TLS certificate returned by the TLS API.
type CertificateView = cpcert.TLSCertificate // @name model.TLSCertificate

// AcmeAccountView is an ACME account returned by the TLS API.
type AcmeAccountView = cpcert.AcmeAccount // @name model.AcmeAccount

// CertificateListItem 包含已签发证书中的 DNS 名称。
type CertificateListItem struct {
	cpcert.TLSCertificate
	DNSNames         []string `json:"dns_names"`
	LeafKeyAlgorithm string   `json:"leaf_key_algorithm,omitempty"`
}

// ListCertificates 列出全部证书（不含 PEM）。
func ListCertificates(ctx context.Context) ([]CertificateListItem, error) {
	certificates, err := cpcert.ListCertificates(ctx)
	if err != nil {
		return nil, err
	}
	items := make([]CertificateListItem, 0, len(certificates))
	for i := range certificates {
		certificate := &certificates[i]
		item := CertificateListItem{
			TLSCertificate: *sanitizeCertificateForResponse(certificate),
			DNSNames:       []string{},
		}
		if certificate.CertPEM != "" {
			leaf, err := parseLeafCertificate(certificate.CertPEM)
			if err != nil {
				logger.WarnF(ctx, "[TLS] could not read DNS names for certificate %d: %v", certificate.ID, err)
			} else {
				item.DNSNames = append(item.DNSNames, leaf.DNSNames...)
				item.LeafKeyAlgorithm = publicKeyLabel(leaf)
				item.NotBefore, item.NotAfter = leaf.NotBefore, leaf.NotAfter
			}
		}
		items = append(items, item)
	}
	return items, nil
}

// publicKeyLabel describes the actual issued public key, including imported certificates.
func publicKeyLabel(leaf *x509.Certificate) string {
	switch key := leaf.PublicKey.(type) {
	case *rsa.PublicKey:
		return fmt.Sprintf("RSA %d", key.N.BitLen())
	case *ecdsa.PublicKey:
		return "ECDSA " + key.Curve.Params().Name
	default:
		return leaf.PublicKeyAlgorithm.String()
	}
}

// CertificateDetailView contains certificate metadata and the number of referencing site domains.
type CertificateDetailView struct {
	CertificateView
	LinkedDomains int64 `json:"linked_domains"`
}

func certificatePreview(ctx context.Context, id uint) (*CertificateDetailView, error) {
	cert, err := GetCertificate(ctx, id)
	if err != nil {
		return nil, err
	}
	count, err := cpsite.CountZoneDomainsByCertificateID(ctx, id)
	if err != nil {
		return nil, err
	}
	return &CertificateDetailView{CertificateView: *sanitizeCertificateForResponse(cert), LinkedDomains: count}, nil
}

// GetCertificate 获取证书详情（不含 PEM）。
func GetCertificate(ctx context.Context, id uint) (*cpcert.TLSCertificate, error) {
	return cpcert.GetCertificateByID(ctx, id)
}

// GetCertificateContent 获取证书 PEM 内容。
func GetCertificateContent(ctx context.Context, id uint) (*CertificateContent, error) {
	certificate, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	keyPEM, err := credential.Open(certificate.KeyPEM)
	if err != nil {
		return nil, err
	}
	return &CertificateContent{
		ID:            certificate.ID,
		Name:          certificate.Name,
		CertPEM:       certificate.CertPEM,
		KeyPEM:        keyPEM,
		Remark:        certificate.Remark,
		Provider:      certificate.Provider,
		AcmeAccountID: certificate.AcmeAccountID,
		DNSAccountID:  certificate.DNSAccountID,
		KeyAlgorithm:  certificate.KeyAlgorithm,
		AutoRenew:     certificate.AutoRenew,
		PrimaryDomain: certificate.PrimaryDomain,
		OtherDomains:  certificate.OtherDomains,
		DisableCNAME:  certificate.DisableCNAME,
		SkipDNS:       certificate.SkipDNS,
		DNS1:          certificate.DNS1,
		DNS2:          certificate.DNS2,
		ApplyStatus:   certificate.ApplyStatus,
		ApplyMessage:  certificate.ApplyMessage,
	}, nil
}

// CreateCertificate 从 PEM 创建证书。
func CreateCertificate(ctx context.Context, input CertificateInput) (*cpcert.TLSCertificate, error) {
	certificate, err := buildCertificate(ctx, nil, input)
	if err != nil {
		return nil, err
	}
	if err = mapCertSaveError(cpcert.CreateCertificate(ctx, certificate)); err != nil {
		return nil, err
	}
	return sanitizeCertificateForResponse(certificate), nil
}

// CreateCertificateFromFiles 从上传文件创建证书。
func CreateCertificateFromFiles(ctx context.Context, name string, certFile *multipart.FileHeader, keyFile *multipart.FileHeader, remark string) (*cpcert.TLSCertificate, error) {
	if certFile == nil || keyFile == nil {
		return nil, badRequestError(errCertificateFilesRequired)
	}
	certContent, err := readMultipartFile(certFile)
	if err != nil {
		return nil, err
	}
	keyContent, err := readMultipartFile(keyFile)
	if err != nil {
		return nil, err
	}
	return CreateCertificate(ctx, CertificateInput{
		Name:    name,
		CertPEM: certContent,
		KeyPEM:  keyContent,
		Remark:  remark,
	})
}

// UpdateCertificate 更新上传证书。
func UpdateCertificate(ctx context.Context, id uint, input CertificateInput) (*cpcert.TLSCertificate, error) {
	existing, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	certificate, err := buildCertificate(ctx, existing, input)
	if err != nil {
		return nil, err
	}
	if err = mapCertSaveError(cpcert.SaveCertificate(ctx, certificate)); err != nil {
		return nil, err
	}
	return sanitizeCertificateForResponse(certificate), nil
}

// DeleteCertificate 删除证书。
func DeleteCertificate(ctx context.Context, id uint) error {
	if err := orchestrator.DeleteTLSCertificate(ctx, id); err != nil {
		if errors.Is(err, orchestrator.ErrCertificateReferenced) {
			return conflictError(errCertificateDeleteReferenced)
		}
		return err
	}
	return nil
}

// ApplyCertificate 申请 ACME 证书。
func ApplyCertificate(ctx context.Context, input ApplyInput) (*cpcert.TLSCertificate, error) {
	cert := &cpcert.TLSCertificate{
		Provider: tlsProviderACME,
		CertPEM:  " ",
		KeyPEM:   " ",
	}
	fillAcmeCertificateFields(cert, input)
	if cert.Name == "" {
		return nil, badRequestError(errCertificateNameRequired)
	}
	if err := mapCertSaveError(cpcert.CreateCertificate(ctx, cert)); err != nil {
		return nil, err
	}
	returned := sanitizeCertificateForResponse(cert)
	startAsyncCertificateObtain(ctx, cert, nil)
	return returned, nil
}

// UpdateACMECertificate 更新 ACME 证书配置。
func UpdateACMECertificate(ctx context.Context, id uint, input ApplyInput) (*cpcert.TLSCertificate, error) {
	cert, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cert.Provider != tlsProviderACME {
		return nil, conflictError(errCertificateOnlyACME)
	}
	fillAcmeCertificateFields(cert, input)
	if cert.Name == "" {
		return nil, badRequestError(errCertificateNameRequired)
	}
	if err := mapCertSaveError(cpcert.SaveCertificate(ctx, cert)); err != nil {
		return nil, err
	}
	returned := sanitizeCertificateForResponse(cert)
	startAsyncCertificateObtain(ctx, cert, nil)
	return returned, nil
}

// UpdateCertificateAutoRenew 仅更新 ACME 证书的自动续期开关，不触发重新签发。
func UpdateCertificateAutoRenew(ctx context.Context, id uint, autoRenew bool) (*cpcert.TLSCertificate, error) {
	cert, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cert.Provider != tlsProviderACME {
		return nil, conflictError(errCertificateOnlyACME)
	}
	if cert.ApplyStatus == tlsApplyStatusApplying {
		return nil, conflictError(errCertificateAlreadyApplying)
	}
	cert.AutoRenew = autoRenew
	if err := mapCertSaveError(cpcert.SaveCertificate(ctx, cert)); err != nil {
		return nil, err
	}
	return sanitizeCertificateForResponse(cert), nil
}

// ConvertCertificateToACME 将上传证书转为 ACME 管理。
func ConvertCertificateToACME(ctx context.Context, id uint, input ApplyInput) (*cpcert.TLSCertificate, error) {
	cert, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cert.Provider != "upload" {
		return nil, conflictError(errCertificateOnlyUploadConvert)
	}
	if cert.ApplyStatus == tlsApplyStatusApplying {
		return nil, conflictError(errCertificateAlreadyApplying)
	}
	fillAcmeCertificateFields(cert, input)
	if cert.Name == "" {
		return nil, badRequestError(errCertificateNameRequired)
	}
	cert.ApplyMessage = ""
	if err := mapCertSaveError(cpcert.SaveCertificate(ctx, cert)); err != nil {
		return nil, err
	}
	returned := sanitizeCertificateForResponse(cert)
	startAsyncCertificateObtain(ctx, cert, func(asyncCtx context.Context, certID uint) error {
		latest, err := cpcert.GetCertificateByID(asyncCtx, certID)
		if err != nil {
			return err
		}
		latest.Provider = tlsProviderACME
		latest.ApplyStatus = tlsApplyStatusReady
		latest.ApplyMessage = ""
		return cpcert.SaveCertificate(asyncCtx, latest)
	})
	return returned, nil
}

// RenewCertificate 续期 ACME 证书。
func RenewCertificate(ctx context.Context, id uint) (*cpcert.TLSCertificate, error) {
	return dispatchACMERenewal(ctx, id, false, "manual")
}

// RotateCompromisedCertificate 为疑似泄露的 ACME 证书签发新密钥并吊销旧证书。
func RotateCompromisedCertificate(ctx context.Context, id uint) (*cpcert.TLSCertificate, error) {
	return dispatchACMERenewal(ctx, id, true, "quarantine_rotate")
}

func dispatchACMERenewal(ctx context.Context, id uint, revokePrevious bool, triggeredBy string) (*cpcert.TLSCertificate, error) {
	cert, err := cpcert.GetCertificateByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if cert.Provider != tlsProviderACME {
		return nil, conflictError(errCertificateOnlyACMERenew)
	}

	reqPayload := SSLSingleRenewPayload{
		ID:             id,
		RevokePrevious: revokePrevious,
	}
	if revokePrevious {
		reqPayload.PreviousCertPEM = strings.TrimSpace(cert.CertPEM)
	}
	payload, err := json.Marshal(reqPayload)
	if err != nil {
		return nil, err
	}

	if _, err = task.DispatchTask(ctx, TaskTypeSSLSingleRenew, payload, triggeredBy); err != nil {
		return nil, err
	}

	cert.ApplyStatus = tlsApplyStatusApplying
	cert.ApplyMessage = ""
	if err := cpcert.SaveCertificate(ctx, cert); err != nil {
		return nil, err
	}
	return sanitizeCertificateForResponse(cert), nil
}

// DeleteDNSAccount checks all references in the account deletion transaction.
func DeleteDNSAccount(ctx context.Context, id uint) error {
	return dnsaccount.Delete(ctx, id, func(txCtx context.Context, accountID uint) error {
		count, err := cpcert.CountCertificatesByDNSAccountID(txCtx, accountID)
		if err != nil {
			return err
		}
		if count > 0 {
			return conflictError(errDNSAccountInUse)
		}
		removed, err := pointing.RemoveUnusedAccountConnection(txCtx, accountID)
		if err != nil {
			return err
		}
		if !removed {
			return conflictError(errDNSAccountUsedByDNS)
		}
		return nil
	})
}

// GetDefaultAcmeAccount 获取默认 ACME 账号。
func GetDefaultAcmeAccount(ctx context.Context) (*cpcert.AcmeAccount, error) {
	account, err := cpcert.GetDefaultAcmeAccount(ctx)
	if err != nil {
		return nil, err
	}
	return sanitizeAcmeAccountForResponse(account), nil
}

func startAsyncCertificateObtain(ctx context.Context, cert *cpcert.TLSCertificate, afterSuccess func(context.Context, uint) error) {
	// Snapshot struct value and capture obtainTLSCertificate before spawning goroutine.
	certClone := *cert
	obtainFn := obtainTLSCertificate
	asyncCtx := context.WithoutCancel(ctx)
	go func(c *cpcert.TLSCertificate) {
		if err := obtainFn(asyncCtx, c); err != nil {
			logger.WarnF(asyncCtx, "[TLS] async ACME obtain failed for cert %d: %v", c.ID, err)
			return
		}
		if afterSuccess == nil {
			return
		}
		if err := afterSuccess(asyncCtx, c.ID); err != nil {
			logger.WarnF(asyncCtx, "[TLS] async post-obtain finalize failed for cert %d: %v", c.ID, err)
		}
	}(&certClone)
}

func mapCertSaveError(err error) error {
	if err == nil {
		return nil
	}
	if db.IsUniqueConstraintError(err) {
		return conflictError(errCertificateNameExists)
	}
	return err
}

func buildCertificate(_ context.Context, existing *cpcert.TLSCertificate, input CertificateInput) (*cpcert.TLSCertificate, error) {
	name := strings.TrimSpace(input.Name)
	certPEM := strings.TrimSpace(input.CertPEM)
	keyPEM := strings.TrimSpace(input.KeyPEM)
	remark := strings.TrimSpace(input.Remark)
	if name == "" {
		return nil, badRequestError(errCertificateNameRequired)
	}
	if certPEM == "" || keyPEM == "" {
		return nil, badRequestError(errCertificateContentRequired)
	}
	parsed, err := tls.X509KeyPair([]byte(certPEM), []byte(keyPEM))
	if err != nil {
		return nil, badRequestWrap(fmt.Errorf("%s: %w", errCertificateContentInvalid, err))
	}
	if len(parsed.Certificate) == 0 {
		return nil, badRequestError(errCertificateContentInvalid)
	}
	leaf, err := parseLeafCertificate(certPEM)
	if err != nil {
		return nil, err
	}
	sealedKey, err := credential.Seal(keyPEM)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		existing = &cpcert.TLSCertificate{
			Provider:    "upload",
			ApplyStatus: tlsApplyStatusReady,
		}
	}
	existing.Name = name
	existing.CertPEM = certPEM
	existing.KeyPEM = sealedKey
	existing.NotBefore = leaf.NotBefore
	existing.NotAfter = leaf.NotAfter
	existing.Remark = remark
	return existing, nil
}

func fillAcmeCertificateFields(cert *cpcert.TLSCertificate, input ApplyInput) {
	cert.Name = strings.TrimSpace(input.Name)
	cert.Remark = strings.TrimSpace(input.Remark)
	cert.AcmeAccountID = input.AcmeAccountID
	cert.DNSAccountID = input.DNSAccountID
	cert.KeyAlgorithm = input.KeyAlgorithm
	cert.AutoRenew = input.AutoRenew
	cert.PrimaryDomain = strings.TrimSpace(input.PrimaryDomain)
	cert.OtherDomains = strings.TrimSpace(input.OtherDomains)
	cert.DisableCNAME = input.DisableCNAME
	cert.SkipDNS = input.SkipDNS
	cert.DNS1 = strings.TrimSpace(input.DNS1)
	cert.DNS2 = strings.TrimSpace(input.DNS2)
	cert.ApplyStatus = tlsApplyStatusApplying
}

func sanitizeCertificateForResponse(certificate *cpcert.TLSCertificate) *cpcert.TLSCertificate {
	if certificate == nil {
		return nil
	}
	certCopy := *certificate
	certCopy.CertPEM = ""
	certCopy.KeyPEM = ""
	return &certCopy
}

func sanitizeAcmeAccountForResponse(account *cpcert.AcmeAccount) *cpcert.AcmeAccount {
	if account == nil {
		return nil
	}
	certCopy := *account
	certCopy.PrivateKey = ""
	return &certCopy
}
