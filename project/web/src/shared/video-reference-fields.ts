export const videoReferenceGroups = {
  image: ['image', 'images', 'reference_images', 'start_frame', 'end_frame', 'image_url', 'image_urls', 'reference_image_urls', 'input_reference', 'first_frame_image', 'image_reference', 'style_references', 'element_references'],
  video: ['videos', 'video', 'video_url', 'video_urls', 'reference_videos', 'video_references', 'reference_video_urls', 'input_video'],
  audio: ['audios', 'audio_reference', 'audio_url', 'audio_urls', 'reference_audios', 'audio_references', 'reference_audio_urls'],
} as const

export const videoReferenceKind = new Map<string, string>(Object.entries(videoReferenceGroups).flatMap(([kind, fields]) => fields.map(name => [name, kind] as const)))
export const singleVideoReferenceFields = new Set(['image', 'start_frame', 'end_frame', 'image_url', 'input_reference', 'first_frame_image', 'image_reference', 'video', 'video_url', 'input_video', 'audio_url'])
