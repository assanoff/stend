package history

import "strings"

// TestID returns the id of a test across runs, which renaming the order of
// suites and files does not change: the path of its file under tests/,
// without the extension and the NN. prefixes that order the suites and the
// files, then its matrix variant, if any, in brackets, its pairs joined by
// commas. tests/01.orders/02.create.hurl in the variant
// "locale=de, region=eu" is orders/create[locale=de,region=eu].
func TestID(file, variant string) string {
	path := strings.TrimSuffix(strings.TrimPrefix(file, "tests/"), ".hurl")
	parts := strings.Split(path, "/")
	for i, p := range parts {
		parts[i] = dropOrder(p)
	}
	id := strings.Join(parts, "/")
	var pairs []string
	for p := range strings.SplitSeq(variant, ",") {
		if p = strings.TrimSpace(p); p != "" {
			pairs = append(pairs, p)
		}
	}
	if len(pairs) > 0 {
		id += "[" + strings.Join(pairs, ",") + "]"
	}
	return id
}

// dropOrder returns name without the prefix that orders it: digits and a
// dot, as in 01.orders. A name that is nothing but a prefix stays.
func dropOrder(name string) string {
	i := 0
	for i < len(name) && name[i] >= '0' && name[i] <= '9' {
		i++
	}
	if i == 0 || i+1 >= len(name) || name[i] != '.' {
		return name
	}
	return name[i+1:]
}
