'use strict';

// This runs before the page is drawn, so that a saved theme does not flash.
{
  const saved = localStorage.getItem('theme');
  if (saved === 'light' || saved === 'dark') document.documentElement.dataset.theme = saved;
}
