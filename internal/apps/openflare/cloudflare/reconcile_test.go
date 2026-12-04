// Copyright 2026 Arctel.net
// SPDX-License-Identifier: Elastic-2.0

package cloudflare

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Rain-kl/OpenFlare/internal/testhelper/testdb/fixtures"

	"github.com/Rain-kl/OpenFlare/internal/controlplane/dns/pointing"

	"github.com/Rain-kl/OpenFlare/internal/apps/openflare/credential"
	dnsaccount "github.com/Rain-kl/OpenFlare/internal/controlplane/dns/account"
	db "github.com/Rain-kl/OpenFlare/internal/infra/persistence"
	"github.com/Rain-kl/OpenFlare/internal/model"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type fakeClient struct {
	records      []DNSRecord
	created      *RecordInput
	updated      *RecordInput
	deleted      []string
	deleteErrors map[string]error
}

func (client *fakeClient) VerifyToken(context.Context) error { return nil }
func (client *fakeClient) FindZone(context.Context, string) (*Zone, error) {
	return &Zone{ID: "zone-1", Name: "example.com"}, nil
}
func (client *fakeClient) GetRecord(context.Context, string, string) (*DNSRecord, error) {
	return nil, errors.New("not found")
}
func (client *fakeClient) ListRecords(_ context.Context, _, _ string, recordType string) ([]DNSRecord, error) {
	items := make([]DNSRecord, 0, len(client.records))
	for _, record := range client.records {
		if record.Type == "" || record.Type == recordType {
			items = append(items, record)
		}
	}
	return items, nil
}
func (client *fakeClient) CreateRecord(_ context.Context, _ string, input RecordInput) (*DNSRecord, error) {
	client.created = &input
	return &DNSRecord{ID: "record-created", Type: input.Type, Name: input.Name, Content: input.Content, Proxied: input.Proxied}, nil
}
func (client *fakeClient) UpdateRecord(_ context.Context, _, id string, input RecordInput) (*DNSRecord, error) {
	client.updated = &input
	return &DNSRecord{ID: id, Type: input.Type, Name: input.Name, Content: input.Content, Proxied: input.Proxied}, nil
}
func (client *fakeClient) DeleteRecord(_ context.Context, _, recordID string) error {
	client.deleted = append(client.deleted, recordID)
	return client.deleteErrors[recordID]
}

func setupCloudflareLogicDB(t *testing.T) (context.Context, uint) {
	t.Helper()
	conn, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{DisableForeignKeyConstraintWhenMigrating: true})
	if err != nil {
		t.Fatalf("gorm.Open() error = %v", err)
	}
	if err := conn.AutoMigrate(
		&fixtures.CFConnection{}, &fixtures.CFPointingGroup{}, &fixtures.CFPointingMember{},
		&fixtures.Zone{}, &fixtures.ZoneDomain{}, &model.OpenFlareNode{}, &fixtures.DNSAccount{},
	); err != nil {
		t.Fatalf("AutoMigrate() error = %v", err)
	}
	db.SetDB(conn)
	t.Cleanup(func() { db.SetDB(nil) })
	ctx := context.Background()
	sealed, err := credential.Seal(`{"api_token":"test-token"}`)
	if err != nil {
		t.Fatalf("credential.Seal() error = %v", err)
	}
	if err := pointing.UpsertCFConnection(ctx, &pointing.CFConnection{Source: pointing.CFConnectionSourceStandalone, Authorization: sealed, Status: pointing.CFConnectionStatusReady}); err != nil {
		t.Fatalf("UpsertCFConnection() error = %v", err)
	}
	zone := fixtures.Zone{Domain: "example.com"}
	node := model.OpenFlareNode{Name: "edge", NodeID: "node-1", NodeType: "edge_node", IP: "203.0.113.10"}
	if err := conn.Create(&zone).Error; err != nil {
		t.Fatalf("Create(zone) error = %v", err)
	}
	if err := conn.Create(&node).Error; err != nil {
		t.Fatalf("Create(node) error = %v", err)
	}
	domain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "api.example.com"}
	if err := conn.Create(&domain).Error; err != nil {
		t.Fatalf("Create(domain) error = %v", err)
	}
	group := fixtures.CFPointingGroup{Name: "primary", PrimaryNodeID: node.ID, ActiveNodeID: node.ID, DefaultProxied: true, Enabled: true}
	if err := conn.Create(&group).Error; err != nil {
		t.Fatalf("Create(group) error = %v", err)
	}
	member := fixtures.CFPointingMember{GroupID: group.ID, ZoneDomainID: domain.ID, Proxied: true, SyncStatus: pointing.CFMemberSyncPending}
	if err := conn.Create(&member).Error; err != nil {
		t.Fatalf("Create(member) error = %v", err)
	}
	return ctx, member.ID
}

func TestReconcileMemberCreatesMissingARecord(t *testing.T) {
	ctx, memberID := setupCloudflareLogicDB(t)
	fake := &fakeClient{}
	restore := SetClientFactoryForTest(func(string) Client { return fake })
	t.Cleanup(restore)

	if err := ReconcileMember(ctx, memberID); err != nil {
		t.Fatalf("ReconcileMember() error = %v", err)
	}
	if fake.created == nil || fake.created.Content != "203.0.113.10" || !fake.created.Proxied || fake.created.TTL != 1 {
		t.Errorf("CreateARecord input = %+v", fake.created)
	}
	member, err := pointing.GetCFPointingMemberByID(ctx, memberID)
	if err != nil {
		t.Fatalf("GetCFPointingMemberByID() error = %v", err)
	}
	if member.SyncStatus != pointing.CFMemberSyncOK || member.CFRecordID != "record-created" || member.DesiredIP != "203.0.113.10" {
		t.Errorf("reconciled member = %+v", member)
	}
}

func TestReconcileMemberRejectsMultipleSameNameARecords(t *testing.T) {
	ctx, memberID := setupCloudflareLogicDB(t)
	fake := &fakeClient{records: []DNSRecord{{ID: "one"}, {ID: "two"}}}
	restore := SetClientFactoryForTest(func(string) Client { return fake })
	t.Cleanup(restore)

	if err := ReconcileMember(ctx, memberID); err == nil {
		t.Fatal("ReconcileMember() error = nil, want duplicate record error")
	}
	member, err := pointing.GetCFPointingMemberByID(ctx, memberID)
	if err != nil {
		t.Fatalf("GetCFPointingMemberByID() error = %v", err)
	}
	if member.SyncStatus != pointing.CFMemberSyncError || member.LastError == "" {
		t.Errorf("failed member = %+v", member)
	}
}

func TestCreateMemberCopiesGroupDefaultProxied(t *testing.T) {
	ctx, existingMemberID := setupCloudflareLogicDB(t)
	existing, err := pointing.GetCFPointingMemberByID(ctx, existingMemberID)
	if err != nil {
		t.Fatalf("GetCFPointingMemberByID() error = %v", err)
	}
	group, err := pointing.GetCFPointingGroup(ctx, existing.GroupID)
	if err != nil {
		t.Fatalf("GetCFPointingGroup() error = %v", err)
	}
	zone := fixtures.Zone{Domain: "example.net"}
	if err := db.DB(ctx).Create(&zone).Error; err != nil {
		t.Fatalf("Create(zone) error = %v", err)
	}
	domain := fixtures.ZoneDomain{ZoneID: zone.ID, Domain: "www.example.net"}
	if err := db.DB(ctx).Create(&domain).Error; err != nil {
		t.Fatalf("Create(domain) error = %v", err)
	}
	restore := SetDispatchTaskForTest(func(context.Context, string, []byte, string) (string, error) { return "task-1", nil })
	t.Cleanup(restore)

	member, err := CreateMember(ctx, group.ID, MemberCreateInput{ZoneDomainID: domain.ID})
	if err != nil {
		t.Fatalf("CreateMember() error = %v", err)
	}
	if !member.Proxied {
		t.Error("CreateMember() proxied = false, want group default true")
	}
}

func TestDeleteManagedRecordFallsBackWhenCachedRecordIsStale(t *testing.T) {
	ctx, memberID := setupCloudflareLogicDB(t)
	if err := pointing.UpdateCFPointingMemberColumns(ctx, memberID, map[string]any{
		"cf_zone_id":   "zone-1",
		"cf_record_id": "stale-record",
	}); err != nil {
		t.Fatalf("UpdateCFPointingMemberColumns() error = %v", err)
	}
	fake := &fakeClient{
		records:      []DNSRecord{{ID: "actual-record"}},
		deleteErrors: map[string]error{"stale-record": errors.New("not found")},
	}
	restore := SetClientFactoryForTest(func(string) Client { return fake })
	t.Cleanup(restore)

	if err := DeleteManagedRecord(ctx, memberID); err != nil {
		t.Fatalf("DeleteManagedRecord() error = %v", err)
	}
	if len(fake.deleted) != 2 || fake.deleted[0] != "stale-record" || fake.deleted[1] != "actual-record" {
		t.Errorf("deleted record IDs = %v, want [stale-record actual-record]", fake.deleted)
	}
}

func TestUpdateMemberDoesNotDispatchWhenGroupIsDisabled(t *testing.T) {
	ctx, memberID := setupCloudflareLogicDB(t)
	member, err := pointing.GetCFPointingMemberByID(ctx, memberID)
	if err != nil {
		t.Fatalf("GetCFPointingMemberByID() error = %v", err)
	}
	group, err := pointing.GetCFPointingGroup(ctx, member.GroupID)
	if err != nil {
		t.Fatalf("GetCFPointingGroup() error = %v", err)
	}
	group.Enabled = false
	if err = pointing.SaveCFPointingGroup(ctx, group); err != nil {
		t.Fatalf("SaveCFPointingGroup() error = %v", err)
	}
	dispatchCount := 0
	restore := SetDispatchTaskForTest(func(context.Context, string, []byte, string) (string, error) {
		dispatchCount++
		return "task-1", nil
	})
	t.Cleanup(restore)

	updated, err := UpdateMember(ctx, group.ID, memberID, MemberUpdateInput{Proxied: false})
	if err != nil {
		t.Fatalf("UpdateMember() error = %v", err)
	}
	if updated.SyncStatus != pointing.CFMemberSyncPending {
		t.Errorf("UpdateMember() sync status = %q, want %q", updated.SyncStatus, pointing.CFMemberSyncPending)
	}
	if dispatchCount != 0 {
		t.Errorf("dispatch count = %d, want 0", dispatchCount)
	}
}

func TestDNSRoutingUsesLongestSavedScopeAndPreservesItOnFailedRefresh(t *testing.T) {
	ctx, memberID := setupCloudflareLogicDB(t)
	now := time.Now().UTC()
	parent := fixtures.DNSAccount{
		Name: "parent", Type: "cloudflare", Authorization: `{"api_token":"test-token"}`,
		VerificationStatus: fixtures.DNSAccountStatusReady, LastCheckedAt: &now,
		Scopes: []fixtures.DNSAccountScope{{ID: "zone-1", Name: "example.com"}},
	}
	child := fixtures.DNSAccount{
		Name: "child", Type: "tencentcloud", Authorization: `{"secret_id":"test-id","secret_key":"test-key"}`,
		VerificationStatus: fixtures.DNSAccountStatusReady, LastCheckedAt: &now,
		Scopes: []fixtures.DNSAccountScope{{ID: "api.example.com", Name: "api.example.com"}},
	}
	require.NoError(t, db.DB(ctx).Create(&parent).Error)
	require.NoError(t, db.DB(ctx).Create(&child).Error)

	state, err := pointing.GetCFPointingMemberContext(ctx, memberID)
	require.NoError(t, err)
	target, err := resolveMemberDNS(ctx, state)
	require.NoError(t, err)
	require.NotNil(t, target.accountID)
	assert.Equal(t, child.ID, *target.accountID)
	assert.False(t, target.supportsProxy)

	require.NoError(t, db.DB(ctx).Model(&child).Update("verification_status", fixtures.DNSAccountStatusError).Error)
	_, err = resolveMemberDNS(ctx, state)
	require.ErrorContains(t, err, "API is unavailable")

	delegation, err := dnsaccount.Resolve(ctx, state.DomainName, true)
	require.NoError(t, err)
	require.NotNil(t, delegation)
	assert.Equal(t, parent.ID, delegation.AccountID)
}
