package apicompat

import "strings"

// Keep published strings immutable and honor caller-supplied seeds, resets
// and replacements. A copied state may have diverged from the last snapshot.
func appendStreamString(buffer **strings.Builder, current, delta string) string {
	if delta == "" {
		return current
	}
	if current == "" {
		*buffer = nil
		return delta
	}
	if *buffer == nil || (*buffer).String() != current {
		*buffer = &strings.Builder{}
		(*buffer).Grow(len(current) + len(delta))
		_, _ = (*buffer).WriteString(current)
	}
	_, _ = (*buffer).WriteString(delta)
	return (*buffer).String()
}

func appendIndexedStreamString(buffers *map[int]*strings.Builder, index int, current, delta string) string {
	previous := (*buffers)[index]
	buffer := previous
	value := appendStreamString(&buffer, current, delta)
	if buffer != previous {
		if *buffers == nil {
			*buffers = make(map[int]*strings.Builder)
		}
		(*buffers)[index] = buffer
	}
	return value
}
