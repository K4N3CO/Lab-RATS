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
    console.error('[CRITICAL SECURITY ERROR] NODE_ENV=production requires non-default values for: ' + missing.join(', '));
    process.exit(1);
  }
}

// Helper to extract cookie from raw Cookie header if req.cookies is unparsed
function getCookieFromHeader(cookieHeader, name) {
  if (!cookieHeader) return null;
  const matches = cookieHeader.match(new RegExp('(?:^|; )' + name.replace(/([\.$?*|{}\(\)\[\]\\\/\+^])/g, '\\$1') + '=([^;]*)'));
  return matches ? decodeURIComponent(matches[1]) : null;
}

// Deterministic per-deployment token handed to agents in relay mode.
// Mirrors getRelayAgentToken() in desktop-agent/main.go and relayToken() in FirebaseConfig.java.
function relayAgentToken(c2Password) {
  const pass = c2Password || process.env.C2_PASSWORD || DEFAULT_C2_PASSWORD;
  return crypto.createHash('sha256').update(String(pass) + '|relay-agent').digest('hex').slice(0, 32);
}

// Generates tokens and attaches them as strict HttpOnly cookies
function issueRotatedCookies(res, userId, tokenFamilyId) {
  const jti = crypto.randomUUID(); // Unique ID for this specific refresh token

  const accessToken = jwt.sign({ userId }, ACCESS_SECRET, { expiresIn: '15m' });
  const refreshToken = jwt.sign(
    { userId, jti, familyId: tokenFamilyId },
    REFRESH_SECRET,
    { expiresIn: '7d' }
  );

  const baseCookieOptions = {
    httpOnly: true,
    secure: IS_PROD, // Render provides free HTTPS automatically in production
    sameSite: IS_PROD ? 'None' : 'Lax'
  };

  res.cookie('access_token', accessToken, {
    ...baseCookieOptions,
    maxAge: 15 * 60 * 1000
  });

  res.cookie('refresh_token', refreshToken, {
    ...baseCookieOptions,
    path: '/api/auth/rotate', // Restricts cookie so it's ONLY sent to the rotation endpoint
    maxAge: 7 * 24 * 60 * 60 * 1000 // 7 days
  });

  return { jti, expiresAt: new Date(Date.now() + 7 * 24 * 60 * 60 * 1000) };
}

// Middleware to protect your private API routes
function requireAuth(req, res, next) {
  const token = req.cookies?.access_token || getCookieFromHeader(req.headers?.cookie, 'access_token');
  if (!token) return res.status(401).json({ error: 'Unauthorized: No access token' });

  jwt.verify(token, ACCESS_SECRET, (err, decoded) => {
    if (err) return res.status(401).json({ error: 'Unauthorized: Token expired or invalid' });
    req.user = decoded;
    next();
  });
}

module.exports = {
  issueRotatedCookies,
  requireAuth,
  relayAgentToken,
  getCookieFromHeader,
  ACCESS_SECRET,
  REFRESH_SECRET,
  DEFAULT_C2_PASSWORD,
  IS_PROD
};
