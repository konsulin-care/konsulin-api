package organizations

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"sync"

	"github.com/konsulin-care/konsulin-api/internal/app/contracts"
	"github.com/konsulin-care/konsulin-api/internal/app/services/fhir_spark/base"
	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/exceptions"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_dto"
	"github.com/konsulin-care/konsulin-api/internal/pkg/fhir_http_client"

	"go.uber.org/zap"
)

var (
	organizationFhirClientInstance contracts.OrganizationFhirClient
	onceOrganizationFhirClient     sync.Once
)

type organizationFhirClient struct {
	*base.ResourceClient
}

func NewOrganizationFhirClient(baseUrl string, logger *zap.Logger) contracts.OrganizationFhirClient {
	onceOrganizationFhirClient.Do(func() {
		organizationFhirClientInstance = &organizationFhirClient{
			ResourceClient: base.New(baseUrl, constvars.ResourceOrganization, logger),
		}
	})
	return organizationFhirClientInstance
}

func (c *organizationFhirClient) FindAll(ctx context.Context, nameFilter, fetchType string, page, pageSize int) ([]fhir_dto.Organization, int, error) {
	requestID, _ := ctx.Value(constvars.CONTEXT_REQUEST_ID_KEY).(string)
	c.Log.Info("organizationFhirClient.FindAll called",
		zap.String(constvars.LoggingRequestIDKey, requestID),
	)

	requestUrl := c.BaseUrl
	params := url.Values{}
	if nameFilter != "" {
		params.Set("name:contains", nameFilter)
	}
	if fetchType == constvars.FhirFetchResourceTypePaged {
		params.Set("page", fmt.Sprintf("%d", page))
		params.Set("_count", fmt.Sprintf("%d", pageSize))
	}
	if encoded := params.Encode(); encoded != "" {
		requestUrl += "?" + encoded
	}

	c.Log.Info("organizationFhirClient.FindAll built URL",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.String(constvars.LoggingFhirUrlKey, requestUrl),
	)

	respBody, err := c.Client.Do(ctx, constvars.MethodGet, requestUrl, nil)
	if err != nil {
		c.Log.Error("organizationFhirClient.FindAll FHIR error",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.Error(err),
		)
		return nil, 0, exceptions.ErrGetFHIRResource(err, constvars.ResourceOrganization)
	}

	var result struct {
		Total int `json:"total"`
		Entry []struct {
			FullUrl  string                `json:"fullUrl"`
			Resource fhir_dto.Organization `json:"resource"`
		} `json:"entry"`
	}
	if err := json.Unmarshal(respBody, &result); err != nil {
		c.Log.Error("organizationFhirClient.FindAll error decoding response",
			zap.String(constvars.LoggingRequestIDKey, requestID),
			zap.Error(err),
		)
		return nil, 0, exceptions.ErrDecodeResponse(err, constvars.ResourceOrganization)
	}

	organizations := make([]fhir_dto.Organization, len(result.Entry))
	for i, entry := range result.Entry {
		organizations[i] = entry.Resource
	}

	c.Log.Info("organizationFhirClient.FindAll succeeded",
		zap.String(constvars.LoggingRequestIDKey, requestID),
		zap.Int(constvars.LoggingOrganizationCountKey, len(organizations)),
	)
	return organizations, result.Total, nil
}

func (c *organizationFhirClient) FindOrganizationByID(ctx context.Context, organizationID string) (*fhir_dto.Organization, error) {
	return fhir_http_client.GetResource[fhir_dto.Organization](ctx, c.Log, c.Client, c.BaseUrl, organizationID,
		constvars.ResourceOrganization, constvars.LoggingOrganizationIDKey)
}

func (c *organizationFhirClient) Update(ctx context.Context, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	return c.write(ctx, constvars.MethodPut, organization)
}

// Create POSTs a new Organization resource and returns the stored copy,
// including the id assigned by the FHIR server.
func (c *organizationFhirClient) Create(ctx context.Context, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	return c.write(ctx, constvars.MethodPost, organization)
}

// write sends the organization to the FHIR server using the given HTTP method
// and returns the stored copy. It backs both Update (PUT) and Create (POST).
func (c *organizationFhirClient) write(ctx context.Context, method string, organization fhir_dto.Organization) (*fhir_dto.Organization, error) {
	return fhir_http_client.WriteResource(fhir_http_client.WriteResourceInput[fhir_dto.Organization]{
		Ctx: ctx, Log: c.Log, Client: c.Client, Method: method,
		BaseUrl: c.BaseUrl, ID: organization.ID, Resource: &organization,
		ResourceName: constvars.ResourceOrganization, IDLogKey: constvars.LoggingOrganizationIDKey,
	})
}

// FindByIdentifier searches Organizations by the identifier system|value pair
// and returns all decoded matches (empty when nothing matches).
func (c *organizationFhirClient) FindByIdentifier(ctx context.Context, system, value string) ([]fhir_dto.Organization, error) {
	requestUrl := fmt.Sprintf("%s?identifier=%s", c.BaseUrl, url.QueryEscape(system+"|"+value))
	return fhir_http_client.SearchResources[fhir_dto.Organization](ctx, c.Log, c.Client, requestUrl,
		constvars.ResourceOrganization)
}
