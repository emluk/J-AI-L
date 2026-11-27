import { memo, useState, type ReactNode } from "react";
import ReactMarkdown, { type Components } from "react-markdown";
import remarkGfm from "remark-gfm";
import rehypeSanitize, { defaultSchema } from "rehype-sanitize";
import rehypeHighlight from "rehype-highlight";
import { Check, Copy } from "lucide-react";
import { api } from "../api/backend";
import { copyText } from "../lib/utils";

// Agent output is untrusted. Raw HTML is never parsed (react-markdown ignores
// it without rehype-raw); the hast tree is additionally sanitized with a
// strict schema, and only http(s)/mailto links survive. Highlighting runs
// after sanitizing and only adds hljs class names.
export const sanitizeSchema = {
  ...defaultSchema,
  protocols: { href: ["http", "https", "mailto"], src: [] },
  attributes: {
    ...defaultSchema.attributes,
    code: [["className", /^language-[\w-]+$/]],
    "*": (defaultSchema.attributes?.["*"] ?? []).filter((a) => a !== "style"),
  },
  tagNames: (defaultSchema.tagNames ?? []).filter((t) => !["img", "picture", "source", "video", "audio", "iframe", "object", "embed", "form", "input", "button", "svg", "math"].includes(t)),
};

function textOf(node: ReactNode): string {
  if (typeof node === "string" || typeof node === "number") return String(node);
  if (Array.isArray(node)) return node.map(textOf).join("");
  if (node && typeof node === "object" && "props" in (node as any)) return textOf((node as any).props.children);
  return "";
}

function CodeBlock({ children, className }: { children?: ReactNode; className?: string }) {
  const [copied, setCopied] = useState(false);
  const lang = /language-([\w-]+)/.exec(className ?? "")?.[1];
  const text = textOf(children).replace(/\n$/, "");
  return (
    <div className="group relative my-2 overflow-hidden rounded-md border bg-code text-[12.5px] text-[#e6e6e6]">
      <div className="flex h-7 items-center justify-between border-b border-white/10 px-3 text-[11px] text-white/50">
        <span>{lang ?? "text"}</span>
        <button
          className="flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-white/10 hover:text-white"
          onClick={async () => {
            if (await copyText(text)) {
              setCopied(true);
              setTimeout(() => setCopied(false), 1500);
            }
          }}
        >
          {copied ? <Check className="size-3" /> : <Copy className="size-3" />}
          {copied ? "Copied" : "Copy"}
        </button>
      </div>
      <pre className="overflow-x-auto px-3 py-2.5 font-mono leading-relaxed">
        <code className={className}>{children}</code>
      </pre>
    </div>
  );
}

const components: Components = {
  pre: ({ children }) => <>{children}</>,
  code: ({ className, children, node }) => {
    const isBlock = !!className || (node?.position && node.position.start.line !== node.position.end.line) || /\n/.test(textOf(children));
    if (!isBlock) return <code>{children}</code>;
    return <CodeBlock className={className}>{children}</CodeBlock>;
  },
  a: ({ href, children }) => (
    <a
      href={href}
      onClick={(e) => {
        e.preventDefault();
        if (href) void api.OpenExternalURL(href).catch(() => {});
      }}
      rel="noreferrer noopener"
    >
      {children}
    </a>
  ),
};

export const Markdown = memo(function Markdown({ text }: { text: string }) {
  return (
    <div className="prose-chat">
      <ReactMarkdown remarkPlugins={[remarkGfm]} rehypePlugins={[[rehypeSanitize, sanitizeSchema], [rehypeHighlight, { detect: false, ignoreMissing: true }]]} components={components} skipHtml>
        {text}
      </ReactMarkdown>
    </div>
  );
});
