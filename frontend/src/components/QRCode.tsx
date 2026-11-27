import { useEffect, useState } from "react";
import QR from "qrcode";

/** Renders a QR code locally (no network) as an SVG data URL. */
export function QRCode({ value, size = 168, label }: { value: string; size?: number; label?: string }) {
  const [src, setSrc] = useState<string>();
  useEffect(() => {
    let live = true;
    QR.toString(value, { type: "svg", margin: 1, errorCorrectionLevel: "M" })
      .then((svg) => live && setSrc("data:image/svg+xml;charset=utf-8," + encodeURIComponent(svg)))
      .catch(() => live && setSrc(undefined));
    return () => {
      live = false;
    };
  }, [value]);
  if (!src) return null;
  return <img src={src} width={size} height={size} alt={label ?? "QR code"} className="rounded bg-white p-1" />;
}
