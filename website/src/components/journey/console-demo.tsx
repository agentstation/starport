'use client';

import { useEffect, useRef, useState } from 'react';

import { GITHUB_URL } from '@/lib/layout.shared';

// The transcript links to repository files that the site does not serve, so
// the reader opens it in the repository.
export const CONSOLE_TRANSCRIPT_URL = `${GITHUB_URL}/blob/main/docs/assets/console-demo/TRANSCRIPT.md`;

export const CONSOLE_POSTER_URL = '/demo/console/poster.png';

// The poster loads when the tour is this close to the viewport, so a reader
// who scrolls to it sees the frame, and a reader who leaves at the hero
// does not download it.
export const CONSOLE_POSTER_MARGIN = '600px 0px';

export function ConsoleDemo() {
  const videoRef = useRef<HTMLVideoElement>(null);
  const [poster, setPoster] = useState<string | undefined>(undefined);

  useEffect(() => {
    const video = videoRef.current;
    if (!video) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        setPoster(CONSOLE_POSTER_URL);
        observer.disconnect();
      },
      { rootMargin: CONSOLE_POSTER_MARGIN },
    );
    observer.observe(video);
    return () => observer.disconnect();
  }, []);

  // The width and height attributes give the frame its 16:10 box before the
  // poster arrives, and the poster has the same size, so it shifts nothing.
  return (
    <figure className="console-demo">
      <video ref={videoRef} controls playsInline preload="none" poster={poster} width={1280} height={800} aria-label="Starport Console tour">
        <source src="/demo/console/console.mp4" type="video/mp4" />
        <source src="/demo/console/console.webm" type="video/webm" />
        <a href="/demo/console/console.mp4">Watch the Console tour</a>
      </video>
      <figcaption>
        Choose a model, inspect its offerings, and open provider credential setup.{' '}
        <a href={CONSOLE_TRANSCRIPT_URL}>Read the transcript</a> or{' '}
        <a href="/demo/console/console.mp4">open the video</a>.
      </figcaption>
    </figure>
  );
}
