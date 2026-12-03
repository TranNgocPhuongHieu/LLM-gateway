package model

import (
	"encoding/json"
	"testing"
)

func TestHistoricalTopUpProvidersRemainReadable(t *testing.T) {
	// Providers retired from checkout may still appear on historical rows.
	for _, provider := range []string{
		"epay", "stripe", PaymentProviderBalance,
		"creem", "waffo", "waffo_pancake",
	} {
		t.Run(provider, func(t *testing.T) {
			original := TopUp{Id: 1, UserId: 2, Amount: 123, Money: 4.5,
				TradeNo: "fixture-order", PaymentMethod: provider, PaymentProvider: provider,
				CreateTime: 100, CompleteTime: 200, Status: "success"}
			data, err := json.Marshal(original)
			if err != nil {
				t.Fatal(err)
			}
			var restored TopUp
			if err := json.Unmarshal(data, &restored); err != nil {
				t.Fatal(err)
			}
			if restored != original {
				t.Fatalf("historical %s order changed during serialization", provider)
			}
		})
	}
}
