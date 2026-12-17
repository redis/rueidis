# rueidisentra

`rueidisentra` supplies Microsoft Entra access tokens to rueidis for Azure Managed Redis. It uses the Azure SDK credential you provide and requests the `https://redis.azure.com/.default` scope.

```go
credential, err := azidentity.NewDefaultAzureCredential(nil)
if err != nil {
	return err
}

auth, err := rueidisentra.NewAuthCredentialsFn(credential, principalObjectID)
if err != nil {
	return err
}

client, err := rueidis.NewClient(rueidis.ClientOption{
	InitAddress:       []string{"<your-azure-managed-redis-host>:10000"},
	TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12},
	AuthCredentialsFn: auth,
})
if err != nil {
	return err
}
defer client.Close()
```

Import `github.com/Azure/azure-sdk-for-go/sdk/azidentity` to create `DefaultAzureCredential`. The `principalObjectID` is the UUID of the Entra service principal or managed identity assigned access to the Redis resource. Grant that identity the required Azure Managed Redis data access role. The callback shares token acquisition across connections, refreshes before expiration, and keeps the last valid token during a temporary refresh failure.
