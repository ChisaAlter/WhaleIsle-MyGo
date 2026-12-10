package theme

// SecondaryInk returns the active resolved palette's secondary label for a
// scheme (--dsw-alias-label-secondary), as a CSS color.
func SecondaryInk(dark bool) string {
	t := Default()
	if dark {
		return t.Dark.Secondary
	}
	return t.Light.Secondary
}

// PrimaryInk returns the active resolved palette's body label
// (--dsw-alias-label-primary) for a scheme, as a CSS color.
func PrimaryInk(dark bool) string {
	t := Default()
	if dark {
		return t.Dark.FG
	}
	return t.Light.FG
}
