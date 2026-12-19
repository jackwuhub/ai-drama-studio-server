export interface CapabilityField {
  name: string; label: string; type: 'text' | 'integer' | 'number' | 'enum' | 'boolean'; required: boolean
  default?: string | number | boolean
  options?: string[]; allowed_values?: number[]; minimum?: number; maximum?: number; step?: number
}
export interface CapabilityInput {
  name: string; label: string; required: boolean; max_count: number; max_bytes: number; mime_types: string[]
}
export interface CapabilityRule { type: 'exclusive' | 'requires' | 'allowed_pairs'; fields: string[]; pairs?: string[][] }
export interface ModelCapability {
  id: 'image_generation' | 'image_edit' | 'video_generation' | 'video_upscale'; label: string
  adapter: 'openai_image' | 'gemini_image' | 'aicost_video'
  parameters: CapabilityField[]; inputs: CapabilityInput[]; rules: CapabilityRule[]
}
export interface CapabilityTemplate { schema_version: number; model_id: string; capabilities: ModelCapability[] }
export interface CapabilityDraft { version: number; status: 'draft'; template: CapabilityTemplate; updated_at: string }
export interface CapabilityValues {
  capability: string; parameters: Record<string, unknown>; files: { field: string; mime: string; bytes: number }[]
}
export interface CapabilityCheck {
  valid: boolean; paid_request_sent: false; parameters: Record<string, unknown>; route: { method: string; path: string }
}
