package main

import (
	"encoding/json"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/client"
)

const facilityListLong = `List the facilities of your tenant.

This is POST /api/facilities/search with a cursor: it returns whole facilities
and pages properly, which the legacy GET list does not — that one returns a
reduced projection and cannot express these filters.

By default you get the first page. --all follows the cursor to the end, and says
so on stderr if it stops early rather than pretending it reached it.

  fft facility list --status ONLINE --type SUPPLIER
  fft facility list --all --size 250 -o json | jq -r '.[].tenantFacilityId'
  fft facility list --sort name:asc --total

stdout carries the facilities and nothing else. The total, the truncation notice
and every other remark go to stderr, so a pipe into jq is never contaminated.`

// facilitySortFields are the fields the API will sort by. The search API accepts
// exactly one — not zero of them, and not two.
var facilitySortFields = []string{"id", "name", "status", "type", "tenantFacilityId", "locationType", "lastModified"}

// facilityQueryTooComplexHint names the exact-match filter a facility search has.
const facilityQueryTooComplexHint = "A smaller --size will not help: the API's cost is in the --sort or the filter over the whole collection, not in the page.\n" +
	"Narrow the search instead: 'fft facility list --tenant-facility-id <id>', and drop --sort."

func newFacilityListCmd(deps *Deps) *cobra.Command {
	var (
		status   []string
		typ      string
		tenantID string
		sortBy   string
		page     pageFlags
	)

	cmd := &cobra.Command{
		Use:   "list",
		Short: "List facilities",
		Long:  facilityListLong,
		Args:  usageArgs(cobra.NoArgs),

		Annotations: map[string]string{annotationOperationID: "searchFacility"},

		RunE: func(cmd *cobra.Command, _ []string) error {
			query, err := facilityQuery(status, typ, tenantID)
			if err != nil {
				return err
			}

			payload := client.FacilitySearchPayload{Query: query}
			if payload.Sort, err = facilitySort(sortBy); err != nil {
				return err
			}

			err = runSearch(cmd, deps, client.FacilitySearch[json.RawMessage](), staticQuery(payload), page, facilityList())
			return refineQueryTooComplex(err, facilityQueryTooComplexHint)
		},
	}

	flags := cmd.Flags()
	flags.StringSliceVar(&status, "status", nil,
		"Only facilities in these states: "+strings.Join(facilityStatuses(), ", "))
	flags.StringVar(&typ, "type", "",
		"Only facilities of this type: "+strings.Join(facilityTypes(), " or "))
	flags.StringVar(&tenantID, "tenant-facility-id", "", "Only the facility with this tenantFacilityId")
	flags.StringVar(&sortBy, "sort", "",
		"Sort by one field, as field:asc or field:desc ("+strings.Join(facilitySortFields, ", ")+")")
	page.register(flags, "facilities", client.DefaultSize)

	registerEnumCompletion(cmd, "status", facilityStatuses())
	registerEnumCompletion(cmd, "type", facilityTypes())

	return cmd
}

// facilityQuery turns the filter flags into the API's query. Every value is
// checked here, because the API's own answer to an unknown status is a 400 that
// does not name the field it disliked.
func facilityQuery(status []string, typ, tenantID string) (api.FacilitySearchQuery, error) {
	var query api.FacilitySearchQuery

	if len(status) > 0 {
		in := make([]api.FacilityStatusEnumFilterIn, 0, len(status))
		for _, requested := range status {
			valid, err := enumValue("status", requested, facilityStatuses())
			if err != nil {
				return query, err
			}
			in = append(in, api.FacilityStatusEnumFilterIn(valid))
		}
		query.Status = &api.FacilityStatusEnumFilter{In: &in}
	}

	if typ != "" {
		validType, err := enumValue("type", typ, facilityTypes())
		if err != nil {
			return query, err
		}
		typeFilter := api.FacilityTypeEnumFilterEq(validType)
		query.Type = &api.FacilityTypeEnumFilter{Eq: &typeFilter}
	}

	if tenantID != "" {
		query.TenantFacilityId = &api.StringFilter{Eq: &tenantID}
	}

	return query, nil
}

// facilitySort parses --sort into the API's sort object, which is a struct with
// exactly one field set rather than a string.
func facilitySort(value string) ([]api.FacilitySort, error) {
	return parseSort(value, facilitySortFields, func(entry *api.FacilitySort, field, dir string) bool {
		switch field {
		case "id":
			entry.Id = ptr(api.FacilitySortId(dir))
		case "name":
			entry.Name = ptr(api.FacilitySortName(dir))
		case "status":
			entry.Status = ptr(api.FacilitySortStatus(dir))
		case "type":
			entry.Type = ptr(api.FacilitySortType(dir))
		case "tenantfacilityid":
			entry.TenantFacilityId = ptr(api.FacilitySortTenantFacilityId(dir))
		case "locationtype":
			entry.LocationType = ptr(api.FacilitySortLocationType(dir))
		case "lastmodified":
			entry.LastModified = ptr(api.FacilitySortLastModified(dir))
		default:
			return false
		}
		return true
	})
}
