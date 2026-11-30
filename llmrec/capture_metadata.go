package llmrec

// AttemptMetadata describes a wire attempt without copying its body. Status is
// the observed HTTP status, before any provider-specific quota normalization.
type AttemptMetadata struct {
	Status    int
	BodyBytes int
}

// Metadata returns independent status/size snapshots. Raw bodies remain private
// to Capture's existing wire API and never enter this diagnostics projection.
func (c *Capture) Metadata() []AttemptMetadata {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]AttemptMetadata, len(c.attempts))
	for i, a := range c.attempts {
		bodyBytes := a.bodyBytes
		if !c.metadataOnly {
			bodyBytes = a.body.Len()
		}
		out[i] = AttemptMetadata{Status: a.status, BodyBytes: bodyBytes}
	}
	return out
}

func (c *Capture) recordingPresence() (request, response bool) {
	if c == nil {
		return false, false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	// A response attempt exists even when its body was empty or never consumed.
	return c.requestSeen || c.request != "", len(c.attempts) > 0
}

// MetadataPresence reports whether a request attempt and response attempt were
// observed without exposing any body content.
func (c *Capture) MetadataPresence() (request, response bool) {
	return c.recordingPresence()
}
