package scim

import (
	"encoding/json"
	"strconv"
	"strings"
)

// Filter is the one filter form this server supports: an attribute equal to
// a string. Okta and Microsoft Entra ID send only this form when they look
// up a user or a group before they create it.
type Filter struct {
	// Attribute is the canonical spelling from the allowed list. It is empty
	// when the request had no filter.
	Attribute string
	Value     string
}

// ParseFilter reads `attribute eq "value"`. The attribute must be one of
// allowed, compared without case. Every other expression is invalidFilter.
func ParseFilter(expression string, allowed ...string) (Filter, error) {
	expression = strings.TrimSpace(expression)
	if expression == "" {
		return Filter{}, nil
	}
	attribute, rest, found := strings.Cut(expression, " ")
	if !found {
		return Filter{}, BadRequest(TypeInvalidFilter, "a filter must have the form: attribute eq \"value\"")
	}
	operator, operand, found := strings.Cut(strings.TrimSpace(rest), " ")
	if !found || !strings.EqualFold(operator, "eq") {
		return Filter{}, BadRequest(TypeInvalidFilter, "only the eq operator is supported")
	}
	canonical := ""
	for _, name := range allowed {
		if strings.EqualFold(name, attribute) {
			canonical = name
		}
	}
	if canonical == "" {
		return Filter{}, BadRequest(TypeInvalidFilter, "filtering on "+strconv.Quote(attribute)+" is not supported")
	}
	operand = strings.TrimSpace(operand)
	var value string
	if !strings.HasPrefix(operand, `"`) || json.Unmarshal([]byte(operand), &value) != nil {
		return Filter{}, BadRequest(TypeInvalidFilter, "the filter value must be one quoted string")
	}
	return Filter{Attribute: canonical, Value: value}, nil
}

// Page is one window of a query result. StartIndex is 1-based.
type Page struct {
	StartIndex int
	Count      int
}

// ParsePage reads startIndex and count. A startIndex below 1 is 1, a
// negative count is 0, and a count above maxResults is maxResults.
func ParsePage(startIndex, count string, maxResults int) (Page, error) {
	page := Page{StartIndex: 1, Count: maxResults}
	if startIndex != "" {
		value, err := strconv.Atoi(startIndex)
		if err != nil {
			return Page{}, BadRequest(TypeInvalidValue, "startIndex must be an integer")
		}
		page.StartIndex = max(value, 1)
	}
	if count != "" {
		value, err := strconv.Atoi(count)
		if err != nil {
			return Page{}, BadRequest(TypeInvalidValue, "count must be an integer")
		}
		page.Count = min(max(value, 0), maxResults)
	}
	return page, nil
}

// Slice returns the bounds of this page in a result of total items.
func (p Page) Slice(total int) (int, int) {
	from := min(p.StartIndex-1, total)
	return from, min(from+p.Count, total)
}
