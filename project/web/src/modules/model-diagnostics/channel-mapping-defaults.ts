import type { ChannelMapping } from '../../api/model-templates'
import type { UpstreamModelType } from '../../api/types'

// These routes and identity fields are the defaults implemented by the
// Xiaoxiao adapter. Response fallbacks remain in the adapter because a
// mandatory JSON Pointer would reject responses that omit optional fields.
export function xiaoxiaoMappingDefaults(type: UpstreamModelType, protocol?: string): ChannelMapping {
  const route = type === 'video' && protocol === 'openai_videos' ? '/v1/videos'
    : type === 'image' && protocol === 'openai_image_edit' ? '/v1/images/edits'
    : type === 'image' && protocol === 'openai_images' ? '/v1/images/generations'
    : type === 'text' && protocol === 'openai_chat' ? '/v1/chat/completions' : undefined
  if (!route) return { version: 1 }
  const fields = type === 'video'
    ? ['model', 'prompt', 'seconds', 'resolution', 'size', 'aspect_ratio', 'reference_images', 'reference_videos', 'reference_audios']
    : type === 'image' ? ['model', 'prompt', 'size', 'quality', 'n', ...(protocol === 'openai_image_edit' ? ['image'] : [])]
    : ['model', 'messages', 'stream']
  const response = type === 'video' ? ['id', 'request_id', 'status', 'progress', 'error', 'outputs']
    : type === 'image' ? ['request_id', 'task_id', 'data'] : ['request_id', 'choices', 'usage']
  const responseFields = Object.fromEntries(response.map(field => [field, '/' + field]))
  return { version: 1, request_fields: Object.fromEntries(fields.map(field => [field, field])),
    submit_fields: responseFields, ...(type === 'video' ? { task_fields: { ...responseFields } } : {}),
    submit_path: route, ...(type === 'video' ? { task_path: '/v1/videos/{id}' } : {}) }
}

export function mergeChannelMapping(defaults: ChannelMapping, saved?: ChannelMapping): ChannelMapping {
  return { ...defaults, ...saved, version: 1,
    ...(defaults.request_fields || saved?.request_fields
      ? { request_fields: { ...defaults.request_fields, ...saved?.request_fields } } : {}),
    ...(defaults.submit_fields || saved?.submit_fields ? { submit_fields: { ...defaults.submit_fields, ...saved?.submit_fields } } : {}),
    ...(defaults.task_fields || saved?.task_fields ? { task_fields: { ...defaults.task_fields, ...saved?.task_fields } } : {}) }
}
