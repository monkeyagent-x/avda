import { useLayoutEffect, useId, useRef, type ReactNode } from "react";
import { Button } from "./ui";

export default function PreviewDialog({
  open,
  title,
  description,
  className = "",
  children,
  onClose,
}: {
  open: boolean;
  title: string;
  description?: string;
  className?: string;
  children: ReactNode;
  onClose: () => void;
}) {
  const dialogRef = useRef<HTMLDialogElement>(null);
  const id = useId();
  const titleID = `${id}-title`;
  const descriptionID = description ? `${id}-description` : undefined;

  useLayoutEffect(() => {
    const dialog = dialogRef.current;
    if (!dialog) return;
    if (open && !dialog.open) dialog.showModal();
    else if (!open && dialog.open) dialog.close();
  }, [open]);

  return (
    <dialog
      ref={dialogRef}
      className={`preview-dialog ${className}`}
      aria-labelledby={titleID}
      aria-describedby={descriptionID}
      onClose={() => { if (open) onClose(); }}
      onCancel={(event) => { event.preventDefault(); onClose(); }}
      onClick={(event) => { if (event.target === event.currentTarget) onClose(); }}
    >
      <header className="preview-dialog-header">
        <div>
          <h2 id={titleID}>{title}</h2>
          {description && <p id={descriptionID}>{description}</p>}
        </div>
        <Button type="button" className="preview-dialog-close" onClick={onClose}>关闭</Button>
      </header>
      <div className="preview-dialog-content">{children}</div>
    </dialog>
  );
}
