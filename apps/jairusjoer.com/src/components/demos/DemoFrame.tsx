import { memo, type ReactNode } from 'react';

export interface Props {
  children?: ReactNode;
  footer?: ReactNode;
  links?: Record<string, string>;
}

export default memo(function DemoFrame({ children, footer, links }: Props) {
  const hasLinks = links && Object.entries(links).length > 0;

  return (
    <section className="not-prose rounded-outer bg-background-subtle relative space-y-1.5 overflow-hidden p-1.5">
      {hasLinks && (
        <header className="absolute top-3 right-3 flex justify-end gap-1.5 font-medium">
          {Object.entries(links).map(([label, path]) => (
            <a
              key={label}
              className="bg-background-subtle rounded-inner hover:text-foreground focus:text-foreground px-1.5"
              href={`https://github.com/jairusjoer/jairusjoer/blob/main/apps/jairusjoer.com/${path}`}
              rel="noopener noreferrer"
              target="_blank"
            >
              {label}
            </a>
          ))}
        </header>
      )}

      <div className="bg-background rounded-inner grid place-content-center overflow-hidden px-1.5 py-12">
        {children}
      </div>

      {footer && <footer className="bg-background-subtle rounded-inner space-y-1.5 p-1.5">{footer}</footer>}
    </section>
  );
});
