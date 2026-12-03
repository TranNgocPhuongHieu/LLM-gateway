package controller

import "github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"

func isPaymentComplianceConfirmed() bool {
	return operation_setting.IsPaymentComplianceConfirmed()
}
