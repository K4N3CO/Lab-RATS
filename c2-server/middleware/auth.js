const jwt = require('jsonwebtoken');
const crypto = require('crypto');

const DEFAULT_ACCESS_SECRET = 'lab_rats_c2_access_secret_key_2026_super_secure_987654321';
const DEFAULT_REFRESH_SECRET = 'lab_rats_c2_refresh_secret_key_2026_super_secure_123456789';

const IS_PROD = process.env.NODE_ENV === 'production';

const ACCESS_SECRET = process.env.ACCESS_SECRET || DEFAULT_ACCESS_SECRET;
const REFRESH_SECRET = process.env.REFRESH_SECRET || DEFAULT_REFRESH_SECRET;

// Enforce production security check: Server MUST NOT run in production with default JWT secrets
if (IS_PROD) {
  if (!process.env.ACCESS_SECRET || process.env.ACCESS_SECRET === DEFAULT_ACCESS_SECRET) {
    console.error('[CRITICAL SECURITY ERROR] ACCESS_SECRET environment variable is unset or using default fallback in production.');
    process.exit(1);
  }
  if (!process.env.REFRESH_SECRET || process.env.REFRESH_SECRET === DEFAULT_REFRESH_SECRET) {
    console.error('[CRITICAL SECURITY ERROR] REFRESH_SECRET environment variable is unset or using default fallback in production.');
    process.exit(1);
  }
}

// Helper to extract cookie from raw Cookie header if req.cookies is unparsed
function getCookieFromHeader(cookieHeader, name) {
  if (!cookieHeader) return null;
  const matches = cookieHeader.match(new RegExp('(?:^|; )' + name.replace(/([\.$?*|{}\(\)\[\]\\\/\+^])/g, '\\$1') + '=([^;]*)'));
  return matches ? decodeURIComponent(matches[1]) : null;
}

// Generates tokens and attaches them as strict HttpOnly cookies
function issueRotatedCookies(res, userId, tokenFamilyId) {
  const jti = crypto.randomUUID();

  const accessToken = jwt.sign({ userId }, ACCESS_SECRET, { expiresIn: '15m' });
  const refreshToken = jwt.sign(
    { userId, jti, familyId: tokenFamilyId },
    REFRESH_SECRET,
    { expiresIn: '7d' }
  );

  const baseCookieOptions = {
    httpOnly: true,
    secure: IS_PROD,
    sameSite: IS_PROD ? 'None' : 'Lax'
  };

  res.cookie('access_token', accessToken, {
    ...baseCookieOptions,
    maxAge: 15 * 60 * 1000 // 15 minutes
  });

  res.cookie('refresh_token', refreshToken, {
    ...baseCookieOptions,
    path: '/api/auth/rotate',
    maxAge: 7 * 24 * 60 * 60 * 1000 // 7 days
  });

  return { jti, expiresAt: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000) };
}

// Middleware to protect private operator API routes
function requireAuth(req, res, next) {
  const token = req.cookies?.access_token || getCookieFromHeader(req.headers?.cookie, 'access_token');
  if (!token) return res.status(401).json({ error: 'Unauthorized: Access token required' });

  jwt.verify(token, ACCESS_SECRET, (err, decoded) => {
    if (err) return res.status(401).json({ error: 'Unauthorized: Token invalid or expired' });
    req.user = decoded;
    next();
  });
}

module.exports = { issueRotatedCookies, requireAuth, ACCESS_SECRET, REFRESH_SECRET };
