package middlewares

import (
	"context"
	"fmt"
	"net/url"

	"github.com/konsulin-care/konsulin-api/internal/pkg/constvars"
	"github.com/konsulin-care/konsulin-api/internal/pkg/ownership"
)

// checkResearchStudyPut applies the update rule: the caller must target an
// existing study id, may only edit a study whose stored principalInvestigator
// belongs to them (a researcher PractitionerRole, or their own Practitioner for
// legacy studies), and may not transfer the principal investigator. A study id
// that does not exist yet is treated as a create, because Blaze upserts on PUT.
//
// Parameters: ctx is the request context; req is the PUT request; oc is the
// caller's ownership context; clients supplies the ResearchStudy finder and the
// PractitionerRole client.
// Returns: a studyWriteDeniedError, or nil when the update may proceed.
func checkResearchStudyPut(
	ctx context.Context,
	req rbacRequest,
	oc *ownership.OwnershipContext,
	clients rbacClients,
) error {
	pathID := researchStudyPathID(req.url)
	if pathID == "" {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: a study update must target a study id", ownership.ErrStudyWriteForbidden)}
	}
	if clients.researchStudy == nil {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: the stored study cannot be read", ownership.ErrStudyWriteForbidden)}
	}
	stored, err := clients.researchStudy.Search(ctx, constvars.ResourceResearchStudy, url.Values{"_id": {pathID}})
	if err != nil {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: the stored study cannot be read: %s", ownership.ErrStudyWriteForbidden, err)}
	}
	if len(stored) > 1 {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: study id %q matched several studies", ownership.ErrStudyWriteForbidden, pathID)}
	}
	if len(stored) == 0 {
		// Blaze creates the study on PUT when the id is unknown, so the create
		// rule applies.
		return checkResearchStudyPost(ctx, req, oc, clients)
	}
	if err := resolveResearcherRoles(ctx, clients.practitionerRole, practitionerIDOf(oc), oc); err != nil {
		return &studyWriteDeniedError{err: fmt.Errorf(
			"%w: cannot resolve the caller's researcher roles: %s", ownership.ErrStudyWriteForbidden, err)}
	}
	if err := ownership.ValidateStudyUpdate(stored[0], req.resource, oc); err != nil {
		return &studyWriteDeniedError{err: err}
	}
	return nil
}

// researchStudyPathID extracts the ResearchStudy id targeted by the request URL.
// Parameters: rawURL is the request URI (path, optionally with a query string).
// Returns: the path id, or "" for a collection/conditional PUT.
func researchStudyPathID(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	resourceType, id := extractPathResourceID(parsed.Path)
	if resourceType != constvars.ResourceResearchStudy {
		return ""
	}
	return id
}
