package resource

import "errors"

// EffectiveMapBounds returns the first map:bounds attribute, which native
// tiles use, after validating its corners.
func EffectiveMapBounds(media Object) ([]any, error) {
	attrs, _, err := media.ObjectsField("attribute_list")
	if err != nil {
		return nil, err
	}
	for _, attr := range attrs {
		if AttributeType(attr) == MapBoundsType {
			return MapBounds([]byte(attr.Str("value")))
		}
	}
	return nil, errors.New("media has no native map:bounds attribute; use maps media edit")
}
