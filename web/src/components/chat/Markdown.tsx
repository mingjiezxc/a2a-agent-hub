import Markdown, { type Components } from 'react-markdown'
import remarkGfm from 'remark-gfm'
import { cn } from '../../lib/utils'

/**
 * Markdown renderer for assistant messages. Raw HTML is never enabled:
 * react-markdown escapes it by default, which is the contract we want for
 * agent-generated content.
 */
const components: Components = {
  a({ node, ...props }) {
    void node
    return <a {...props} target="_blank" rel="noreferrer noopener" />
  },
  img({ node, ...props }) {
    void node
    return <img {...props} alt={props.alt ?? ''} loading="lazy" referrerPolicy="no-referrer" />
  },
  pre({ node, ...props }) {
    void node
    return <pre {...props} tabIndex={0} role="region" aria-label="代码块" />
  },
}

export function ChatMarkdown({ content, className }: { content: string; className?: string }) {
  return (
    <div className={cn('markdown-body', className)}>
      <Markdown remarkPlugins={[remarkGfm]} components={components}>
        {content}
      </Markdown>
    </div>
  )
}
