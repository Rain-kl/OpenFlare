// Copyright 2026 Arctel.net
// SPDX-License-Identifier: AGPL-3.0-only

package fixtures

import "time"

// SmartDNSPolicy stores a SmartDNS traffic routing policy and its compiled JDM decision graph.
type SmartDNSPolicy struct {
	ID                  uint
	Name                string
	Description         string
	ScopeType           string
	ScopeDomainsJSON    string
	StrategyType        string
	Priority            int
	TTL                 int
	MaxAnswers          int
	Enabled             bool
	IsDefault           bool
	FallbackStrategy    string
	FallbackNodeIDsJSON string
	ConfigJSON          string
	JDMJSON             string
	Revision            int
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// TableName returns the GORM table name.
func (SmartDNSPolicy) TableName() string {
	return "of_dns_policies"
}
