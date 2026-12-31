package cloudprovider

type alicloudResourceCleaner struct {
}

func NewAliCloudResourcesCleaner(secretData map[string][]byte) ResourceCleaner {
	return &alicloudResourceCleaner{}
}

func (rc alicloudResourceCleaner) Do(_ Guard) error {
	return nil
}
