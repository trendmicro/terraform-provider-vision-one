package publish

import (
	"fmt"
	"strings"
	"time"

	"github.com/Azure/azure-sdk-for-go/sdk/storage/azblob/sas"
)

// PackageURI is the plain blob URL of a package (no credential).
func PackageURI(accountURL, container, blobName string) string {
	return strings.TrimRight(accountURL, "/") + "/" + container + "/" + blobName
}

// ReadSAS returns the blob URL with a read-only SAS valid for ttl, signed with the
// storage account key. It is minted at publish time and never a planned value.
func ReadSAS(accountURL, accountName, accountKey, container, blobName string, ttl time.Duration) (string, error) {
	cred, err := azblobSharedKey(accountName, accountKey)
	if err != nil {
		return "", fmt.Errorf("storage key: %w", err)
	}
	now := time.Now().UTC().Add(-5 * time.Minute)
	v := sas.BlobSignatureValues{
		Protocol:      sas.ProtocolHTTPS,
		StartTime:     now,
		ExpiryTime:    now.Add(ttl + 5*time.Minute),
		Permissions:   (&sas.BlobPermissions{Read: true}).String(),
		ContainerName: container,
		BlobName:      blobName,
	}
	q, err := v.SignWithSharedKey(cred)
	if err != nil {
		return "", fmt.Errorf("sign: %w", err)
	}
	return PackageURI(accountURL, container, blobName) + "?" + q.Encode(), nil
}
