package model

import (
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
)

func resetQuotaDataCache(t *testing.T) {
	t.Helper()
	CacheQuotaDataLock.Lock()
	CacheQuotaData = make(map[string]*QuotaData)
	CacheQuotaDataLock.Unlock()
	oldEnabled := common.DataExportEnabled
	common.DataExportEnabled = true
	t.Cleanup(func() {
		common.DataExportEnabled = oldEnabled
		CacheQuotaDataLock.Lock()
		CacheQuotaData = make(map[string]*QuotaData)
		CacheQuotaDataLock.Unlock()
	})
}

func storedQuota(t *testing.T, userID int) (count int64, quota int64) {
	t.Helper()
	var row struct {
		Count int64
		Quota int64
	}
	if err := DB.Table("quota_data").Select("COALESCE(SUM(count), 0) AS count, COALESCE(SUM(quota), 0) AS quota").
		Where("user_id = ?", userID).Scan(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.Count, row.Quota
}

func logUsage(userID int, quota int) {
	LogQuotaData(QuotaDataLogParams{UserID: userID, Username: "u", ModelName: "m", Quota: quota, CreatedAt: 7200, TokenUsed: 1})
}

func TestFlushQuotaDataForReadWritesWhenStale(t *testing.T) {
	setupSelfUsageTestDB(t)
	resetQuotaDataCache(t)

	logUsage(1, 100)
	logUsage(1, 50)
	quotaDataLastFlush.Store(time.Now().Add(-quotaDataReadMaxAge).UnixNano())
	FlushQuotaDataForRead()
	if count, quota := storedQuota(t, 1); count != 2 || quota != 150 {
		t.Fatalf("after a stale read: count %d quota %d, want 2 and 150", count, quota)
	}

	// Right after a flush, a read does not write again; the next flush adds
	// to the same hourly row.
	logUsage(1, 25)
	FlushQuotaDataForRead()
	if count, _ := storedQuota(t, 1); count != 2 {
		t.Fatalf("a fresh read flushed: count %d, want 2", count)
	}
	SaveQuotaDataCache()
	if count, quota := storedQuota(t, 1); count != 3 || quota != 175 {
		t.Fatalf("after the next flush: count %d quota %d, want 3 and 175", count, quota)
	}
}

func TestFlushQuotaDataForReadDisabled(t *testing.T) {
	setupSelfUsageTestDB(t)
	resetQuotaDataCache(t)
	common.DataExportEnabled = false

	logUsage(1, 100)
	quotaDataLastFlush.Store(0)
	FlushQuotaDataForRead()
	if count, _ := storedQuota(t, 1); count != 0 {
		t.Fatalf("flushed with data export disabled: count %d", count)
	}
}

func TestFlushQuotaDataDuringShutdown(t *testing.T) {
	setupSelfUsageTestDB(t)
	resetQuotaDataCache(t)

	logUsage(2, 10)
	stop := FlushQuotaDataDuringShutdown()
	defer stop()
	if count, _ := storedQuota(t, 2); count != 1 {
		t.Fatalf("pending usage not saved at shutdown start: count %d", count)
	}

	// Requests that finish while the server drains are saved within a second.
	logUsage(2, 20)
	deadline := time.Now().Add(3 * time.Second)
	for {
		if count, quota := storedQuota(t, 2); count == 2 && quota == 30 {
			break
		}
		if time.Now().After(deadline) {
			count, quota := storedQuota(t, 2)
			t.Fatalf("drained usage not saved: count %d quota %d", count, quota)
		}
		time.Sleep(50 * time.Millisecond)
	}
	stop()
	stop() // idempotent
}
