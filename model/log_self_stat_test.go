package model

import (
	"testing"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestSumUsedQuotaForUserCountsOnlyThatUser(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	oldDB, oldLogDB := DB, LOG_DB
	oldMainType, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	DB, LOG_DB = db, db
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		DB, LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMainType, oldLogType)
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&Log{}); err != nil {
		t.Fatal(err)
	}

	// User 1 renamed itself to a LIKE pattern that matches the other names;
	// user 4 holds a name an earlier account once used.
	rows := []Log{
		{UserId: 1, Username: "%ri%", Type: LogTypeConsume, Quota: 10},
		{UserId: 2, Username: "Dimitrii", Type: LogTypeConsume, Quota: 200},
		{UserId: 3, Username: "Trnhieu", Type: LogTypeConsume, Quota: 3000},
		{UserId: 3, Username: "alice", Type: LogTypeConsume, Quota: 40000},
		{UserId: 4, Username: "alice", Type: LogTypeConsume, Quota: 5},
	}
	if err := db.Create(&rows).Error; err != nil {
		t.Fatal(err)
	}

	cases := map[int]int{1: 10, 2: 200, 3: 43000, 4: 5}
	for userId, want := range cases {
		stat, err := SumUsedQuotaForUser(userId, 0, 0, "", "", 0, "")
		if err != nil {
			t.Fatalf("user %d: %v", userId, err)
		}
		if stat.Quota != want {
			t.Errorf("user %d quota = %d, want %d", userId, stat.Quota, want)
		}
	}

	if _, err := SumUsedQuotaForUser(0, 0, 0, "", "", 0, ""); err == nil {
		t.Fatal("expected an error for a missing user id")
	}

	// The admin stat keeps its username search, wildcards included:
	// "%ri%" matches "%ri%" and "Dimitrii", not "Trnhieu".
	stat, err := SumUsedQuota(0, 0, 0, "", "%ri%", "", 0, "")
	if err != nil {
		t.Fatal(err)
	}
	if stat.Quota != 210 {
		t.Errorf("admin wildcard quota = %d, want 210", stat.Quota)
	}
}

func TestUsernameRejectsLikeWildcard(t *testing.T) {
	for name, wantErr := range map[string]bool{"%ri%": true, "a%b": true, "alice_01": false, "tuanxedich28_0evfra": false} {
		user := User{Username: name}
		err := common.Validate.StructPartial(&user, "Username")
		if (err != nil) != wantErr {
			t.Errorf("username %q: err = %v, want error %v", name, err, wantErr)
		}
	}
}
