//go:build !linux

package quota

// GetProjectID is a non-linux stub that returns a zero project id.
func GetProjectID(_ string) (uint32, error) {
	return 0, nil
}

// GetQuotaByProjectID is a non-linux stub that returns a zero quota.
func GetQuotaByProjectID(_ string, _ uint32) (uint64, error) {
	return 0, nil
}

// SetQuotaByProjectID is a non-linux stub that performs no action.
func SetQuotaByProjectID(_ string, _ uint32, _ uint64) error {
	return nil
}

// HasQuotaSupport is a non-linux stub that reports quota support as available.
func HasQuotaSupport(_ string) (bool, error) {
	return true, nil
}

// HasExt4ProjectQuotaSupport is a non-linux stub that reports quota support as available.
func HasExt4ProjectQuotaSupport(_ string) (bool, error) {
	return true, nil
}

// SetProjectID is a non-linux stub that performs no action.
func SetProjectID(_ string, _ uint32) error {
	return nil
}

// SetFileProjectID is a non-linux stub that performs no action.
func SetFileProjectID(_ string, _ uint32) error {
	return nil
}

// GetExt4QuotaByProjectID is a non-linux stub that returns a zero quota.
func GetExt4QuotaByProjectID(_ string, _ uint32) (uint64, error) {
	return 0, nil
}

// SetExt4QuotaByProjectID is a non-linux stub that performs no action.
func SetExt4QuotaByProjectID(_ string, _ uint32, _ uint64) error {
	return nil
}
