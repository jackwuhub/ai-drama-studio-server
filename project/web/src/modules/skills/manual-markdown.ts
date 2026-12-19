import MarkdownIt from 'markdown-it'

const markdown = new MarkdownIt({ html: false, linkify: false })

// Uploaded manuals are untrusted. Never emit remote resources or navigable
// links (including relative links) from a document preview.
markdown.renderer.rules.link_open = () => ''
markdown.renderer.rules.link_close = () => ''
markdown.renderer.rules.image = (tokens, index) => markdown.utils.escapeHtml(tokens[index].content)

export function renderManualMarkdown(source: string): string {
  return markdown.render(source)
}
