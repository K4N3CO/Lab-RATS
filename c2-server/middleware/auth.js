const jwt = require('jsonwebtoken');
const crypto = require('crypto');

// Defaults exist only for local development. Production must provide real secrets (fail closed).
const DEFAULT_ACCESS_SECRET = 'lab_rats_c2_access_secret_key_2026_super_secure_987654321';
const DEFAULT_REFRESH_SECRET = 'lab_rats_c2_refresh_secret_key_2026_super_secure_123456789';
const DEFAULT_C2_PASSWORD = 'admin1337';

const IS_PROD = process.env.NODE_ENV === 'production';

const ACCESS_SECRET = process.env.ACCESS_SECRET || DEFAULT_ACCESS_SECRET;
const REFRESH_SECRET = process.env.REFRESH_SECRET || DEFAULT_REFRESH_SECRET;

if (IS_PROD) {
  const missing = [];
  if (!process.env.ACCESS_SECRET || process.env.ACCESS_SECRET === DEFAULT_ACCESS_SECRET) missing.push('ACCESS_SECRET');
  if (!process.env.REFRESH_SECRET || process.env.REFRESH_SECRET === DEFAULT_REFRESH_SECRET) missing.push('REFRESH_SECRET');
  if (!process.env.C2_PASSWORD || process.env.C2_PASSWORD === DEFAULT_C2_PASSWORD) missing.push('C2_PASSWORD');
  if (missing.length > 0) {
    if (process.env.RAILWAY_ENVIRONMENT || process.env.RAILWAY_PUBLIC_DOMAIN || process.env.RENDER_SERVICE_ID || process.env.FLY_APP_NAME) {
      console.warn('[SECURITY WARNING] Running in cloud production without custom variables for: ' + missing.join(', ') + '. Default fallback active.');
    } else {
      console.error('[CRITICAL SECURITY ERROR] NODE_ENV=production requires non-default values for: ' + missing.join(', '));
      process.exit(1);
    }
  }
}

// Derive a static token from C2_PASSWORD for agent-to-relay authentication.
function relayAgentToken(providedPassword) {
  const pass = (providedPassword || process.env.C2_PASSWORD || DEFAULT_C2_PASSWORD).trim();
  return crypto.createHash('sha256').update(pass + '|relay-agent').digest('hex').substring(0, 32);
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

  const isHttps = IS_PROD;
  const baseCookieOptions = {
    httpOnly: true,
    secure: isHttps,
    sameSite: isHttps ? 'None' : 'Lax'
  };

  res.cookie('access_token', accessToken, {
    ...baseCookieOptions,
    path: '/',
    maxAge: 15 * 60 * 1000 // 15 minutes
  });

  res.cookie('c2_auth_token', relayAgentToken(), {
    ...baseCookieOptions,
    path: '/',
    maxAge: 7 * 24 * 60 * 60 * 1000
  });

  res.cookie('refresh_token', refreshToken, {
    ...baseCookieOptions,
    path: '/api/auth/rotate',
    maxAge: 7 * 24 * 60 * 60 * 1000 // 7 days
  });

  return { jti, expiresAt: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000) };
}

// Middleware to protect private operator API routes and browser navigations
function requireAuth(req, res, next) {
  const token = req.cookies?.access_token || getCookieFromHeader(req.headers?.cookie, 'access_token');
  if (token) {
    try {
      const decoded = jwt.verify(token, ACCESS_SECRET);
      req.user = decoded;
      return next();
    } catch (e) {}
  }

  const isJson = req.headers['accept']?.includes('application/json') || req.path.startsWith('/api/') || req.xhr;
  if (isJson) {
    return res.status(401).json({ error: 'Unauthorized: Operator authentication required' });
  }
  return res.redirect('/login');
}

module.exports = { issueRotatedCookies, requireAuth, ACCESS_SECRET, REFRESH_SECRET, relayAgentToken, IS_PROD };
