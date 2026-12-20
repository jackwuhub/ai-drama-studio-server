// Package requestlimit defines limits shared by API ingress and upstream adapters.
package requestlimit

// GenerationBytes is the maximum encoded AI generation request size. Individual
// assets, metadata, model inputs, and responses have separate limits.
const GenerationBytes = 100 << 20
