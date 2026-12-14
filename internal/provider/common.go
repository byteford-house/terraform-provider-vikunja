package provider

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/diag"

	"github.com/byteford-house/terraform-provider-vikunja/internal/client"
)

// apiClient returns the provider's client from the ProviderData handed to a
// resource's Configure, or nil when the provider is not configured yet.
func apiClient(data any, diags *diag.Diagnostics) *client.ClientWithResponses {
	if data == nil {
		return nil
	}
	c, ok := data.(*client.ClientWithResponses)
	if !ok {
		diags.AddError("Unexpected provider data", fmt.Sprintf("Expected *client.ClientWithResponses, got %T.", data))
		return nil
	}
	return c
}

// childID is the Terraform id of a resource that lives under a parent: the
// parent's id and the child's key, separated by a slash.
func childID(parent int64, key string) string {
	return strconv.FormatInt(parent, 10) + "/" + key
}

// splitImportID splits an import id of the form "<numeric parent id>/<key>".
func splitImportID(id string) (parent int64, key string, err error) {
	left, right, ok := strings.Cut(id, "/")
	if ok {
		parent, err = strconv.ParseInt(left, 10, 64)
	}
	if !ok || err != nil || parent <= 0 || right == "" {
		return 0, "", fmt.Errorf("expected <id>/<key>, got %q", id)
	}
	return parent, right, nil
}

// splitNumericImportID splits "<numeric parent id>/<numeric id>".
func splitNumericImportID(id string) (parent, child int64, err error) {
	parent, key, err := splitImportID(id)
	if err != nil {
		return 0, 0, err
	}
	child, err = strconv.ParseInt(key, 10, 64)
	if err != nil || child <= 0 {
		return 0, 0, fmt.Errorf("expected <id>/<id> with two numeric ids, got %q", id)
	}
	return parent, child, nil
}

// lastPage reports whether page was the last one of a list: the header
// x-pagination-total-pages says so, or, when a server does not send it, an
// empty page does. Callers that look for one item use it instead of eachPage,
// so that a missing header costs a request and never a wrong "not found".
func lastPage(resp *http.Response, page, items int) bool {
	if items == 0 {
		return true
	}
	total, _ := strconv.Atoi(resp.Header.Get("x-pagination-total-pages"))
	return total > 0 && page >= total
}

// eachPage calls fetch for page 1, 2, ... until the total number of pages
// that Vikunja reports in x-pagination-total-pages is reached, or until fetch
// returns stop = true. fetch returns the response so the header can be read.
func eachPage(fetch func(page int) (resp *http.Response, stop bool, err error)) error {
	for page := 1; page <= maxPages; page++ {
		resp, stop, err := fetch(page)
		if err != nil || stop {
			return err
		}
		total, _ := strconv.Atoi(resp.Header.Get("x-pagination-total-pages"))
		if page >= total {
			return nil
		}
	}
	return nil
}
