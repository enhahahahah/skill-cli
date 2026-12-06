package capability

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/getkin/kin-openapi/openapi3"
)

type uploadXMLBuffer struct {
	bytes.Buffer
	limit int64
}

func (b *uploadXMLBuffer) Write(data []byte) (int, error) {
	if int64(len(data)) > b.limit-int64(b.Len()) {
		return 0, uploadLimitError()
	}
	return b.Buffer.Write(data)
}

func encodeXMLUpload(ref *openapi3.SchemaRef, value any, limit int64) ([]byte, error) {
	schema := schemaValue(ref)
	if schema == nil {
		return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", "structured XML requires an explicit schema")
	}
	root := ""
	const component = "#/components/schemas/"
	if strings.HasPrefix(ref.Ref, component) {
		root = strings.NewReplacer("~1", "/", "~0", "~").Replace(strings.TrimPrefix(ref.Ref, component))
	}
	buffer := &uploadXMLBuffer{limit: limit}
	enc := xml.NewEncoder(buffer)
	if err := writeUploadXML(enc, root, schema, value, 0, true); err != nil {
		var fault *Fault
		if errors.As(err, &fault) {
			return nil, err
		}
		return nil, uploadInputError("UPLOAD_ENCODING_UNSUPPORTED", err.Error())
	}
	if err := enc.Flush(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

type uploadXMLName struct {
	local, prefix, namespace string
	attribute, wrapped       bool
}

func uploadXMLNameFor(name string, schema *openapi3.Schema) (uploadXMLName, error) {
	out := uploadXMLName{local: name}
	if schema == nil || schema.XML == nil {
		return out, nil
	}
	config := schema.XML
	if config.Name != "" {
		out.local = config.Name
	}
	out.prefix, out.namespace = config.Prefix, config.Namespace
	out.attribute, out.wrapped = config.Attribute, config.Wrapped
	if nodeType, present := config.Extensions["nodeType"]; present {
		switch nodeType {
		case "element":
			out.attribute = false
		case "attribute":
			out.attribute = true
		default:
			return out, errors.New("XML supports only element and attribute node types")
		}
	}
	if out.prefix != "" && (out.namespace == "" || !validUploadXMLName(out.prefix) || strings.EqualFold(out.prefix, "xml") || strings.EqualFold(out.prefix, "xmlns")) {
		return out, errors.New("XML prefix requires a valid namespace declaration")
	}
	if out.namespace != "" {
		parsed, err := url.Parse(out.namespace)
		if err != nil || !parsed.IsAbs() || !validUploadXMLText(out.namespace) ||
			out.namespace == "http://www.w3.org/XML/1998/namespace" || out.namespace == "http://www.w3.org/2000/xmlns/" {
			return out, errors.New("XML namespace must be a non-reserved absolute URI")
		}
	}
	if out.attribute && out.namespace != "" && out.prefix == "" {
		return out, errors.New("XML attribute namespaces require a prefix")
	}
	return out, nil
}

func (n uploadXMLName) qualified() string {
	if n.prefix == "" {
		return n.local
	}
	return n.prefix + ":" + n.local
}

func validUploadXMLName(s string) bool {
	if s == "" || len(s) > 256 || !utf8.ValidString(s) {
		return false
	}
	for i, char := range s {
		if char == '_' || unicode.IsLetter(char) {
			continue
		}
		if i > 0 && (unicode.IsDigit(char) || unicode.IsMark(char) || char == '-' || char == '.') {
			continue
		}
		return false
	}
	return true
}

func validUploadXMLText(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	for _, char := range s {
		if char == 9 || char == 10 || char == 13 ||
			char >= 0x20 && char <= 0xd7ff ||
			char >= 0xe000 && char <= 0xfffd ||
			char >= 0x10000 && char <= 0x10ffff {
			continue
		}
		return false
	}
	return true
}

func newUploadXMLElement(n uploadXMLName) (xml.StartElement, map[string]string, error) {
	if !validUploadXMLName(n.local) || n.attribute {
		return xml.StartElement{}, nil, errors.New("XML element requires a valid explicit/inferred name")
	}
	tag := xml.StartElement{Name: xml.Name{Local: n.qualified()}}
	namespaces := map[string]string{}
	bindUploadXMLNamespace(&tag, namespaces, n)
	return tag, namespaces, nil
}

func bindUploadXMLNamespace(tag *xml.StartElement, namespaces map[string]string, n uploadXMLName) error {
	if n.namespace == "" {
		return nil
	}
	if old, exists := namespaces[n.prefix]; exists {
		if old != n.namespace {
			return errors.New("conflicting XML namespace prefixes")
		}
		return nil
	}
	namespaces[n.prefix] = n.namespace
	name := "xmlns"
	if n.prefix != "" {
		name += ":" + n.prefix
	}
	tag.Attr = append(tag.Attr, xml.Attr{Name: xml.Name{Local: name}, Value: n.namespace})
	return nil
}

func writeUploadXML(enc *xml.Encoder, name string, schema *openapi3.Schema, value any, depth int, root bool) error {
	if depth > 32 {
		return errors.New("XML exceeds maximum element depth")
	}
	n, err := uploadXMLNameFor(name, schema)
	if err != nil {
		return err
	}
	if items, ok := value.([]any); ok {
		return writeUploadXMLArray(enc, name, n, schema, items, depth, root)
	}
	if n.wrapped {
		return errors.New("XML wrapped applies only to arrays")
	}
	tag, namespaces, err := newUploadXMLElement(n)
	if err != nil {
		return err
	}
	if object, ok := value.(map[string]any); ok {
		return writeUploadXMLObject(enc, tag, namespaces, schema, object, depth)
	}
	text, err := uploadXMLScalar(value)
	if err != nil {
		return err
	}
	if err := enc.EncodeToken(tag); err != nil {
		return err
	}
	if err := enc.EncodeToken(xml.CharData(text)); err != nil {
		return err
	}
	return enc.EncodeToken(tag.End())
}

func writeUploadXMLArray(enc *xml.Encoder, name string, n uploadXMLName, schema *openapi3.Schema, items []any, depth int, root bool) error {
	if n.attribute || schema == nil || schema.Items == nil || schema.Items.Value == nil || len(schema.PrefixItems) != 0 {
		return errors.New("XML arrays require an explicit homogeneous element schema")
	}
	if root && !n.wrapped {
		return errors.New("XML root arrays require an explicit wrapper")
	}
	var wrapper xml.StartElement
	if n.wrapped {
		var err error
		wrapper, _, err = newUploadXMLElement(n)
		if err != nil {
			return err
		}
		if err = enc.EncodeToken(wrapper); err != nil {
			return err
		}
	}
	for _, item := range items {
		if err := writeUploadXML(enc, name, schema.Items.Value, item, depth+1, false); err != nil {
			return err
		}
	}
	if n.wrapped {
		return enc.EncodeToken(wrapper.End())
	}
	return nil
}

func writeUploadXMLObject(enc *xml.Encoder, tag xml.StartElement, namespaces map[string]string, schema *openapi3.Schema, object map[string]any, depth int) error {
	if schema == nil {
		return errors.New("structured XML objects require declared properties")
	}
	keys := make([]string, 0, len(object))
	for key := range object {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	children := make([]string, 0, len(keys))
	attributes := map[string]bool{}
	for _, key := range keys {
		child := schemaValue(schema.Properties[key])
		if child == nil {
			return errors.New("XML object contains a field without a declared schema")
		}
		n, err := uploadXMLNameFor(key, child)
		if err != nil {
			return err
		}
		if !n.attribute {
			children = append(children, key)
			continue
		}
		identity := n.namespace + "\x00" + n.local
		if !validUploadXMLName(n.local) || n.local == "xmlns" || n.wrapped || attributes[identity] {
			return errors.New("invalid or duplicate XML attribute")
		}
		attributes[identity] = true
		text, err := uploadXMLScalar(object[key])
		if err != nil {
			return err
		}
		if err = bindUploadXMLNamespace(&tag, namespaces, n); err != nil {
			return err
		}
		tag.Attr = append(tag.Attr, xml.Attr{Name: xml.Name{Local: n.qualified()}, Value: text})
	}
	if err := enc.EncodeToken(tag); err != nil {
		return err
	}
	for _, key := range children {
		if err := writeUploadXML(enc, key, schema.Properties[key].Value, object[key], depth+1, false); err != nil {
			return err
		}
	}
	return enc.EncodeToken(tag.End())
}

func uploadXMLScalar(value any) (string, error) {
	if value == nil {
		return "", errors.New("XML null values require a dedicated mapping")
	}
	text, err := scalar(value)
	if err != nil {
		return "", fmt.Errorf("XML values must be scalar, including encoded file data: %w", err)
	}
	if !validUploadXMLText(text) {
		return "", errors.New("XML value contains invalid markup characters")
	}
	return text, nil
}
