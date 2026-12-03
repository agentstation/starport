package scim

import (
	"encoding/json"
	"maps"
	"slices"
	"strings"
)

// PatchRequest is the PATCH message.
type PatchRequest struct {
	Schemas    []string         `json:"schemas"`
	Operations []PatchOperation `json:"Operations"`
}

// PatchOperation is one PATCH operation. Op compares without case, because
// Microsoft Entra ID sends "Add", "Replace", and "Remove".
type PatchOperation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path,omitempty"`
	Value json.RawMessage `json:"value,omitempty"`
}

const (
	opAdd     = "add"
	opReplace = "replace"
	opRemove  = "remove"
)

// operations returns each operation with a known op in lowercase, and with
// a path-less object value split into one operation per attribute.
func (r PatchRequest) operations() ([]PatchOperation, error) {
	var expanded []PatchOperation
	for _, operation := range r.Operations {
		op := strings.ToLower(operation.Op)
		switch op {
		case opAdd, opReplace, opRemove:
		default:
			return nil, BadRequest(TypeInvalidSyntax, "op must be add, replace, or remove")
		}
		path := strings.TrimSpace(operation.Path)
		if path != "" {
			expanded = append(expanded, PatchOperation{Op: op, Path: path, Value: operation.Value})
			continue
		}
		if op == opRemove {
			return nil, BadRequest(TypeNoTarget, "remove needs a path")
		}
		var attributes map[string]json.RawMessage
		if err := json.Unmarshal(operation.Value, &attributes); err != nil {
			return nil, BadRequest(TypeInvalidValue, "an operation without a path needs an object value")
		}
		// Sorted names make the result independent of map order.
		for _, name := range slices.Sorted(maps.Keys(attributes)) {
			expanded = append(expanded, PatchOperation{Op: op, Path: name, Value: attributes[name]})
		}
	}
	return expanded, nil
}

func decodeValue(operation PatchOperation, target any) error {
	if err := json.Unmarshal(operation.Value, target); err != nil {
		return BadRequest(TypeInvalidValue, "the value for "+operation.Path+" has the wrong type")
	}
	return nil
}

// ApplyToUser applies the request to a user resource. Attributes this
// server does not store are ignored, so an IdP that sends extra attributes
// still succeeds.
func (r PatchRequest) ApplyToUser(user *User) error {
	operations, err := r.operations()
	if err != nil {
		return err
	}
	for _, operation := range operations {
		if err := applyUser(user, operation); err != nil {
			return err
		}
	}
	return nil
}

func applyUser(user *User, operation PatchOperation) error {
	remove := operation.Op == opRemove
	path := strings.ToLower(operation.Path)
	text := func(field *string) error {
		if remove {
			*field = ""
			return nil
		}
		return decodeValue(operation, field)
	}
	name := func() *Name {
		if user.Name == nil {
			user.Name = &Name{}
		}
		return user.Name
	}
	switch path {
	case "active":
		if remove {
			return BadRequest(TypeMutability, "active cannot be removed")
		}
		var active Bool
		if err := decodeValue(operation, &active); err != nil {
			return err
		}
		user.Active = &active
	case "username":
		if remove {
			return BadRequest(TypeMutability, "userName cannot be removed")
		}
		return decodeValue(operation, &user.UserName)
	case "displayname":
		return text(&user.DisplayName)
	case "externalid":
		return text(&user.ExternalID)
	case "name":
		if remove {
			user.Name = nil
			return nil
		}
		return decodeValue(operation, name())
	case "name.givenname":
		return text(&name().GivenName)
	case "name.familyname":
		return text(&name().FamilyName)
	case "name.formatted":
		return text(&name().Formatted)
	case "emails":
		if remove {
			user.Emails = nil
			return nil
		}
		var emails []Email
		if err := decodeValue(operation, &emails); err != nil {
			return err
		}
		if operation.Op == opReplace {
			user.Emails = emails
		} else {
			user.Emails = append(user.Emails, emails...)
		}
	default:
		if kind, ok := strings.CutPrefix(path, `emails[type eq "`); ok {
			kind, ok = strings.CutSuffix(kind, `"].value`)
			if ok {
				return applyEmail(user, kind, operation)
			}
		}
	}
	return nil
}

// applyEmail handles the `emails[type eq "work"].value` path Microsoft Entra
// ID sends.
func applyEmail(user *User, kind string, operation PatchOperation) error {
	index := -1
	for i, email := range user.Emails {
		if strings.EqualFold(email.Type, kind) {
			index = i
			break
		}
	}
	if operation.Op == opRemove {
		if index >= 0 {
			user.Emails = append(user.Emails[:index], user.Emails[index+1:]...)
		}
		return nil
	}
	var value string
	if err := decodeValue(operation, &value); err != nil {
		return err
	}
	if index >= 0 {
		user.Emails[index].Value = value
		return nil
	}
	user.Emails = append(user.Emails, Email{Value: value, Type: kind, Primary: Bool(len(user.Emails) == 0)})
	return nil
}

// ApplyToGroup applies the request to a group resource. Attributes this
// server does not store are ignored.
func (r PatchRequest) ApplyToGroup(group *Group) error {
	operations, err := r.operations()
	if err != nil {
		return err
	}
	for _, operation := range operations {
		if err := applyGroup(group, operation); err != nil {
			return err
		}
	}
	return nil
}

func applyGroup(group *Group, operation PatchOperation) error {
	path := strings.ToLower(operation.Path)
	switch {
	case path == "displayname":
		if operation.Op == opRemove {
			return BadRequest(TypeMutability, "displayName cannot be removed")
		}
		return decodeValue(operation, &group.DisplayName)
	case path == "externalid":
		if operation.Op == opRemove {
			group.ExternalID = ""
			return nil
		}
		return decodeValue(operation, &group.ExternalID)
	case path == "members":
		var members []Member
		if len(operation.Value) > 0 && string(operation.Value) != "null" {
			if err := decodeValue(operation, &members); err != nil {
				return err
			}
		}
		switch operation.Op {
		case opReplace:
			group.Members = members
		case opAdd:
			group.Members = addMembers(group.Members, members)
		case opRemove:
			if len(members) == 0 {
				group.Members = nil
				return nil
			}
			for _, member := range members {
				group.Members = removeMember(group.Members, member.Value)
			}
		}
	case strings.HasPrefix(path, "members[value eq "):
		target, ok := strings.CutSuffix(operation.Path[len("members[value eq "):], "]")
		var value string
		if !ok || json.Unmarshal([]byte(strings.TrimSpace(target)), &value) != nil {
			return BadRequest(TypeInvalidPath, "a member path must have the form: members[value eq \"id\"]")
		}
		if operation.Op != opRemove {
			return BadRequest(TypeInvalidPath, "a member path supports only remove")
		}
		group.Members = removeMember(group.Members, value)
	}
	return nil
}

func addMembers(current, added []Member) []Member {
	for _, member := range added {
		if !hasMember(current, member.Value) {
			current = append(current, member)
		}
	}
	return current
}

func hasMember(members []Member, value string) bool {
	for _, member := range members {
		if member.Value == value {
			return true
		}
	}
	return false
}

func removeMember(members []Member, value string) []Member {
	kept := members[:0:0]
	for _, member := range members {
		if member.Value != value {
			kept = append(kept, member)
		}
	}
	return kept
}
