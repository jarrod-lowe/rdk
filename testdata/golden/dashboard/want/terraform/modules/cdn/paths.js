// What a path means. The module puts a line before this: startPage is true if a path that is no
// file gets the start page. The CDN may list the bucket, so that S3 can answer that a file is
// missing. So no path may come to S3 as nothing at all, which is how one asks for that list.
function handler(event) {
  const request = event.request;
  // An encoded dot or slash is one to S3 too. Nothing else changes what a path means here.
  const parts = request.uri.replace(/%2e/gi, '.').replace(/%2f/gi, '/').split('/');

  const names = [];
  parts.forEach(function (part) {
    if (part === '..') {
      names.pop();
    } else if (part !== '' && part !== '.') {
      names.push(part);
    }
  });

  // A file's name has a dot in it. So a missing script is missing, and not the start page.
  const isFile = parts[parts.length - 1].indexOf('.') !== -1;
  if (names.length === 0 || (startPage && !isFile)) {
    request.uri = '/index.html';
  }
  return request;
}
