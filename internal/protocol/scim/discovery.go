package scim

// The discovery documents of RFC 7644 section 4. Each is a function of the
// base URL, so the locations name the address the client used.

type supported struct {
	Supported bool `json:"supported"`
}

type filterSupport struct {
	Supported  bool `json:"supported"`
	MaxResults int  `json:"maxResults"`
}

type bulkSupport struct {
	Supported      bool `json:"supported"`
	MaxOperations  int  `json:"maxOperations"`
	MaxPayloadSize int  `json:"maxPayloadSize"`
}

type authenticationScheme struct {
	Type        string `json:"type"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Primary     bool   `json:"primary"`
}

type documentMeta struct {
	ResourceType string `json:"resourceType"`
	Location     string `json:"location"`
}

// ServiceProviderConfigDocument states what this server supports.
type ServiceProviderConfigDocument struct {
	Schemas               []string               `json:"schemas"`
	Patch                 supported              `json:"patch"`
	Bulk                  bulkSupport            `json:"bulk"`
	Filter                filterSupport          `json:"filter"`
	ChangePassword        supported              `json:"changePassword"`
	Sort                  supported              `json:"sort"`
	ETag                  supported              `json:"etag"`
	AuthenticationSchemes []authenticationScheme `json:"authenticationSchemes"`
	Meta                  documentMeta           `json:"meta"`
}

// ServiceProviderConfig returns the configuration document.
func ServiceProviderConfig(baseURL string, maxResults int) ServiceProviderConfigDocument {
	return ServiceProviderConfigDocument{
		Schemas: []string{SchemaServiceProviderConfig},
		Patch:   supported{Supported: true},
		Filter:  filterSupport{Supported: true, MaxResults: maxResults},
		ETag:    supported{Supported: true},
		AuthenticationSchemes: []authenticationScheme{{
			Type:        "oauthbearertoken",
			Name:        "Bearer token",
			Description: "A Starport SCIM token in the Authorization header",
			Primary:     true,
		}},
		Meta: documentMeta{ResourceType: "ServiceProviderConfig", Location: baseURL + "/ServiceProviderConfig"},
	}
}

// ResourceTypeDocument describes one resource endpoint.
type ResourceTypeDocument struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Endpoint    string       `json:"endpoint"`
	Description string       `json:"description"`
	Schema      string       `json:"schema"`
	Meta        documentMeta `json:"meta"`
}

// ResourceTypes returns the User and Group resource types.
func ResourceTypes(baseURL string) []ResourceTypeDocument {
	resourceType := func(name, endpoint, schema, description string) ResourceTypeDocument {
		return ResourceTypeDocument{
			Schemas: []string{SchemaResourceType}, ID: name, Name: name, Endpoint: endpoint,
			Description: description, Schema: schema,
			Meta: documentMeta{ResourceType: "ResourceType", Location: baseURL + "/ResourceTypes/" + name},
		}
	}
	return []ResourceTypeDocument{
		resourceType("User", "/Users", SchemaUser, "A person this deployment knows"),
		resourceType("Group", "/Groups", SchemaGroup, "A Starport team the directory manages"),
	}
}

// Attribute is one attribute definition in a schema document.
type Attribute struct {
	Name          string      `json:"name"`
	Type          string      `json:"type"`
	MultiValued   bool        `json:"multiValued"`
	Required      bool        `json:"required"`
	CaseExact     bool        `json:"caseExact"`
	Mutability    string      `json:"mutability"`
	Returned      string      `json:"returned"`
	Uniqueness    string      `json:"uniqueness"`
	SubAttributes []Attribute `json:"subAttributes,omitempty"`
}

// SchemaDocument describes the attributes of one resource.
type SchemaDocument struct {
	Schemas     []string     `json:"schemas"`
	ID          string       `json:"id"`
	Name        string       `json:"name"`
	Description string       `json:"description"`
	Attributes  []Attribute  `json:"attributes"`
	Meta        documentMeta `json:"meta"`
}

func attribute(name, kind string) Attribute {
	return Attribute{Name: name, Type: kind, Mutability: "readWrite", Returned: "default", Uniqueness: "none"}
}

// Schemas returns the schema documents of the attributes this server stores.
func Schemas(baseURL string) []SchemaDocument {
	userName := attribute("userName", "string")
	userName.Required, userName.Uniqueness = true, "server"
	name := attribute("name", "complex")
	name.SubAttributes = []Attribute{attribute("formatted", "string"), attribute("givenName", "string"), attribute("familyName", "string")}
	emails := attribute("emails", "complex")
	emails.MultiValued = true
	emails.SubAttributes = []Attribute{attribute("value", "string"), attribute("type", "string"), attribute("primary", "boolean")}
	groups := attribute("groups", "complex")
	groups.MultiValued, groups.Mutability = true, "readOnly"
	groups.SubAttributes = []Attribute{attribute("value", "string"), attribute("display", "string")}

	displayName := attribute("displayName", "string")
	displayName.Required, displayName.Uniqueness = true, "server"
	members := attribute("members", "complex")
	members.MultiValued = true
	members.SubAttributes = []Attribute{attribute("value", "string"), attribute("display", "string")}

	document := func(id, name, description string, attributes []Attribute) SchemaDocument {
		return SchemaDocument{
			Schemas: []string{SchemaSchema}, ID: id, Name: name, Description: description, Attributes: attributes,
			Meta: documentMeta{ResourceType: "Schema", Location: baseURL + "/Schemas/" + id},
		}
	}
	return []SchemaDocument{
		document(SchemaUser, "User", "User account", []Attribute{
			userName, attribute("externalId", "string"), name, attribute("displayName", "string"),
			emails, attribute("active", "boolean"), groups,
		}),
		document(SchemaGroup, "Group", "Group", []Attribute{displayName, attribute("externalId", "string"), members}),
	}
}
