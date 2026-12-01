package publish

import "github.com/Azure/azure-sdk-for-go/sdk/storage/azblob"

// azblobSharedKey wraps the storage key as an azblob shared-key credential.
func azblobSharedKey(accountName, accountKey string) (*azblob.SharedKeyCredential, error) {
	return azblob.NewSharedKeyCredential(accountName, accountKey)
}
