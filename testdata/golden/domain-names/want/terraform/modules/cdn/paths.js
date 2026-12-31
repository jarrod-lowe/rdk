// What a path means. The module puts two lines before this: startPage is true if a path that is no
// file gets the start page, and ownName is the name of the site, or '' if it has none of its own.
// The CDN may list the bucket, so that S3 can answer that a file is missing. So no path may come to
// S3 as nothing at all, which is how one asks for that list.
function handler(event) {
  const request = event.request;
  const host = request.headers.host;
  if (ownName !== '' && !(host && host.value.toLowerCase() === ownName)) {
    return toOwnName(request);
  }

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

// The same path and query at the site's own name. It is for now (302), so that no browser remembers
// it if the name changes later.
function toOwnName(request) {
  // What came in is kept as it was, encoded or not. The host is ownName, whatever the path says, as
  // the first / after the name ends it. No path comes without that /, and one that did would get it.
  let target = request.uri.charAt(0) === '/' ? request.uri : '/' + request.uri;
  const query = request.rawQueryString(); // undefined without a ?, and '' with nothing after it
  if (query !== undefined) {
    target += '?' + query;
  }
  // A header holds visible ASCII only, so nothing can end it early and begin another one.
  target = target.replace(/[^\x21-\x7e]+/g, encodeURIComponent);
  return {
    statusCode: 302,
    statusDescription: 'Found',
    headers: { location: { value: 'https://' + ownName + target } },
  };
}
