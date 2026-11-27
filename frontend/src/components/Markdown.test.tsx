import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { Markdown } from "./Markdown";

const render = (md: string) => renderToStaticMarkup(<Markdown text={md} />);

describe("Markdown sanitization of agent output", () => {
  const attacks: [string, string][] = [
    ["script tag", "<script>alert(1)</script>"],
    ["img onerror", '<img src=x onerror="alert(1)">'],
    ["markdown image", "![x](https://attacker.example/track.png)"],
    ["javascript link", "[click](javascript:alert(1))"],
    ["data link", "[click](data:text/html;base64,PHNjcmlwdD5hbGVydCgxKTwvc2NyaXB0Pg==)"],
    ["vbscript link", "[click](vbscript:msgbox)"],
    ["iframe", '<iframe src="https://attacker.example"></iframe>'],
    ["svg", '<svg onload="alert(1)"><circle/></svg>'],
    ["style injection", '<div style="position:fixed;inset:0">overlay</div>'],
    ["form", '<form action="https://attacker.example"><input name=a></form>'],
    ["autolink js", "<javascript:alert(1)>"],
    ["html entity js", "[x](&#106;avascript:alert(1))"],
  ];
  for (const [name, md] of attacks) {
    it(`neutralizes ${name}`, () => {
      const html = render(md).toLowerCase();
      expect(html).not.toMatch(/<script|<iframe|<svg|<img|<form|<input|onerror=|onload=|style=|src=|href="\s*(javascript|vbscript|data):/);
      expect(html).not.toContain("attacker.example/track");
    });
  }

  it("keeps safe content", () => {
    const html = render("**bold** [docs](https://example.com) `code`\n\n```ts\nconst a = 1;\n```");
    expect(html).toContain("<strong>bold</strong>");
    expect(html).toContain('href="https://example.com"');
    expect(html).toContain("Copy");
    expect(html).toContain("hljs");
  });
});
