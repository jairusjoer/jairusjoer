import rss from '@astrojs/rss';
import { site } from '@config';
import { getPublishedPages } from '@scripts/getPublishedPages';
import type { APIRoute } from 'astro';

export const GET: APIRoute = async () => {
  const collection = await getPublishedPages();

  const entries = collection
    .filter((entry) => entry.id.includes('/'))
    .map((entry) => ({
      title: entry.data.title,
      description: entry.data.description,
      link: `/${entry.id}/`,
      pubDate: entry.data.date,
      content: entry.rendered?.html,
    }));

  return rss({
    title: site.title,
    description: site.description,
    site: site.url,
    items: entries,
  });
};
