import type { ModelCapability } from '../../api/model-templates.ts'
import type { ModelProtocol } from '../../api/types.ts'

const protocols: Partial<Record<ModelCapability['id'], string>> = {
  text_chat: 'openai_chat',
  text_responses: 'openai_responses',
  text_claude: 'anthropic_messages',
  text_gemini: 'gemini_generate_content',
}

// Saved routes are authoritative. For a new platform configuration, native
// protocols support images and streaming unless the channel restricts them.
export function textCapabilitySwitches(
  id: ModelCapability['id'], features: ModelProtocol[] | undefined,
) {
  const protocol = protocols[id]
  const routes = features?.filter(route => route.protocol === protocol && route.mode === 'native')
  if (routes?.length) return {
    stream: routes.some(route => route.streaming),
    image: routes.some(route => route.image_input === true),
  }
  return { stream: !!protocol, image: !!protocol }
}
