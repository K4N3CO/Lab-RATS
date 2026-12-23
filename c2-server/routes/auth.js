const express = require('express');
const bcrypt = require('bcrypt');
const jwt = require('jsonwebtoken');
const crypto = require('crypto');
const rateLimit = require('express-rate-limit');
const { issueRotatedCookies, REFRESH_SECRET, relayAgentToken, IS_PROD } = require('../middleware/auth');

const router = express.Router();

const DEFAULT_C2_PASSWORD = 'admin1337';
// Real bcrypt hashes (cost 12): one for the default passcode, one dummy used to keep
// bcrypt.compare() work constant when the supplied passcode does not match the env password.
const DEFAULT_PASSWORD_HASH = '$2b$12$3oBKC2SMZqvmWSJZnpAzd.svEtkrlYL0vWLdiyfWNcXtF2WE9pcSW';
const DUMMY_PASSWORD_HASH = '$2b$12$f6aZ5OEz/TSHV3MZjmWx5.55D6ONUUBMGzaK0j9mq1Q2wjUpgqFam';

function timingSafeEqualStrings(a, b) {
  const ha = crypto.createHash('sha256').update(String(a)).digest();
  const hb = crypto.createHash('sha256').update(String(b)).digest();
  return crypto.timingSafeEqual(ha, hb);
}

// Rate limiter specifically for login attempts
const loginLimiter = rateLimit({
  windowMs: 15 * 60 * 1000,
  max: 5,
  message: { error: 'Too many login attempts. Locked for 15 minutes.' }
});

// In-Memory Database Store for Refresh Tokens & User Data
const refreshTokensStore = new Map();

// Helper to de-obfuscate masked password from UI (e.g. 0x_...)
function deobfuscatePass(pass) {
  if (pass && typeof pass === 'string' && pass.startsWith('0x_')) {
    try {
      const decoded = Buffer.from(pass.substring(3), 'base64').toString('utf8');
      return decoded.split('').reverse().join('');
    } catch (e) {}
  }
  return pass;
}

const db = {
  findUserByEmail: async (email) => {
    return {
      id: 'operator_c2',
      email: email || 'operator@labrats.c2',
      // bcrypt hash of the default passcode 'admin1337' unless PASSWORD_HASH is provided
      passwordHash: process.env.PASSWORD_HASH || DEFAULT_PASSWORD_HASH
    };
  },
  saveRefreshToken: async ({ jti, familyId, userId, expiresAt }) => {
    refreshTokensStore.set(jti, { jti, familyId, userId, expiresAt, used: false });
  },
  findRefreshToken: async (jti) => {
    return refreshTokensStore.get(jti) || null;
  },
  markTokenUsed: async (jti) => {
    const token = refreshTokensStore.get(jti);
    if (token) {
      token.used = true;
      refreshTokensStore.set(jti, token);
    }
  },
  revokeTokenFamily: async (familyId) => {
    for (const [jti, token] of refreshTokensStore.entries()) {
      if (token.familyId === familyId) {
        refreshTokensStore.delete(jti);
      }
    }
  }
};

// POST /api/auth/login or POST /login
router.post('/login', loginLimiter, async (req, res) => {
  let { email, password } = req.body || {};
  if (!password && req.body && req.body.p) password = req.body.p;
  password = deobfuscatePass(password);

  const C2_PASS = process.env.C2_PASSWORD || DEFAULT_C2_PASSWORD;
  const user = await db.findUserByEmail(email);

  // Always run a real bcrypt.compare to keep timing constant even when the env passcode does not match
  let isValid = false;

  if (password && timingSafeEqualStrings(password, C2_PASS)) {
    isValid = true;
    // Burn comparable work so passcode logins do not stand out by latency.
    try { await bcrypt.compare(password, DUMMY_PASSWORD_HASH); } catch (e) {}
  } else {
    try {
      isValid = await bcrypt.compare(password || '', user ? user.passwordHash : DUMMY_PASSWORD_HASH);
    } catch (e) {
      isValid = false;
    }
  }

  // Also accept the operator-configured bcrypt hash (PASSWORD_HASH) when C2_PASSWORD was not matched.
  if (!isValid && user && user.passwordHash && password) {
    try { isValid = await bcrypt.compare(password, user.passwordHash); } catch (e) {}
  }

  const isJson = req.headers['accept']?.includes('application/json') || req.body?.json === 'true' || req.xhr;

  if (!isValid) {
    if (isJson) {
      return res.status(401).json({ success: false, error: 'Invalid C2 passcode.' });
    }
    return res.status(401).send('<!DOCTYPE html><html><body style="background:#02080d;color:#ff3131;font-family:sans-serif;padding:40px;text-align:center;"><h2>ACCESS DENIED</h2><p>Invalid C2 passcode.</p><br><a href="/login" style="color:#00f2ff;">Try Again</a></body></html>');
  }

  const userId = user ? user.id : 'c2_admin';
  const familyId = crypto.randomUUID();
  const { jti, expiresAt } = issueRotatedCookies(res, userId, familyId);
  try {
    await db.saveRefreshToken({ jti, familyId, userId, expiresAt });
  } catch (e) {}

  // Relay-mode agent session token: derived from the shared passcode, never a universal constant.
  res.cookie('c2_auth_token', relayAgentToken(C2_PASS), {
    httpOnly: true,
    path: '/',
    sameSite: IS_PROD ? 'None' : 'Lax',
    secure: IS_PROD,
    maxAge: 7 * 24 * 60 * 60 * 1000
  });

  if (isJson) {
    return res.json({ success: true, message: 'Authenticated successfully.' });
  } else {
    return res.redirect('/');
  }
});

// POST /api/auth/rotate or POST /rotate
router.post('/rotate', async (req, res) => {
  const oldToken = req.cookies?.refresh_token;
  if (!oldToken) return res.status(401).json({ error: 'Missing refresh token.' });

  const secret = process.env.REFRESH_SECRET || REFRESH_SECRET;
  jwt.verify(oldToken, secret, async (err, decoded) => {
    if (err) return res.status(403).json({ error: 'Invalid or expired refresh token.' });

    const storedToken = await db.findRefreshToken(decoded.jti);

    // BREACH DETECTION: Token doesn't exist OR was already rotated!
    if (!storedToken || storedToken.used) {
      await db.revokeTokenFamily(decoded.familyId); // Nuke the entire session chain
      res.clearCookie('access_token');
      res.clearCookie('refresh_token', { path: '/api/auth/rotate' });
      res.clearCookie('c2_auth_token');
      return res.status(403).json({ error: 'Security alert: Token reuse detected. Session terminated.' });
    }

    // Mark current token as spent and issue a new pair in the same family
    await db.markTokenUsed(decoded.jti);
    const { jti, expiresAt } = issueRotatedCookies(res, decoded.userId, decoded.familyId);
    await db.saveRefreshToken({ jti, familyId: decoded.familyId, userId: decoded.userId, expiresAt });

    res.json({ success: true, message: 'Cookies rotated.' });
  });
});

// POST /api/auth/logout or POST /logout
router.post('/logout', async (req, res) => {
  const token = req.cookies?.refresh_token;
  if (token) {
    try {
      const decoded = jwt.decode(token);
      if (decoded?.familyId) await db.revokeTokenFamily(decoded.familyId);
    } catch (e) {}
  }
  res.clearCookie('access_token', { path: '/' });
  res.clearCookie('refresh_token', { path: '/' });
  res.clearCookie('refresh_token', { path: '/api/auth/rotate' });
  res.clearCookie('c2_auth_token', { path: '/' });
  res.clearCookie('token', { path: '/' });

  const isJson = req.headers['accept']?.includes('application/json') || req.body?.json === 'true' || req.xhr;
  if (isJson) {
    return res.json({ success: true, message: 'Logged out. Session invalidated.' });
  }
  return res.redirect('/login');
});

module.exports = router;
