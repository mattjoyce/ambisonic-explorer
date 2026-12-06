"""Follow one harmonic source (a quad's motor tone) and print its bearing.

This is the method that found the take-offs and the circling in the Bark Huts
recording. The point cloud (ambi_doa) shows everything that has a direction;
this picks ONE source by its harmonic structure and follows it.

Usage: python3 track_tone.py file.wav [t0 t1]
Input: 4-channel 24-bit WAV, capsule order FLU FRD BLD BRU, 48 kHz.

Method, per frame (8192 samples, 20 frames a second at 48 kHz):
  1. W = sum of the capsules. Take log|W|, subtract a running median across
     frequency (about +-100 Hz). Peaks now stand above a flat floor whatever
     the background colour is ("whitening").
  2. For each candidate fundamental f0 in 700..2600 Hz, score = whitened
     level at f0 + 2*f0 + 3*f0. A harmonic stack scores high; a single bird
     whistle or broadband noise does not.
  3. Take the best f0. Direction = intensity vector summed over the bins at
     f0 and 2*f0 (and one bin each side).
  4. Report frames whose score and directness pass a threshold.
"""
import sys, struct, numpy as np
from numpy.lib.stride_tricks import sliding_window_view

def read_wav24(path):
    b = open(path, 'rb').read()
    pos = 12; fmt = None
    while pos + 8 <= len(b):
        cid, sz = b[pos:pos+4], struct.unpack('<I', b[pos+4:pos+8])[0]
        if cid == b'fmt ':
            fmt = struct.unpack('<HHIIHH', b[pos+8:pos+24])
        if cid == b'data':
            raw = np.frombuffer(b, dtype=np.uint8, count=min(sz, len(b)-pos-8), offset=pos+8)
            break
        pos += 8 + sz + (sz & 1)
    ch, sr, bits = fmt[1], fmt[2], fmt[5]
    assert bits == 24 and ch == 4, 'this example reads 4-channel 24-bit only'
    n = len(raw) // 12
    a = raw[:n*12].reshape(-1, 3).astype(np.int32)
    v = a[:, 0] | (a[:, 1] << 8) | (a[:, 2] << 16)
    v = np.where(v >= 1 << 23, v - (1 << 24), v)
    return (v.reshape(n, 4) / 8388608.0).astype(np.float32), sr

def track(a, sr, t0, t1, N=8192, hop=2400):
    w = np.hanning(N); r3 = np.sqrt(3.0); pad = 17 * N // 2048   # median width scales with N
    k_lo, k_hi = int(700*N/sr), int(2600*N/sr); cand = np.arange(k_lo, k_hi)
    rows = []
    for i in range(int(t0*sr/hop), int((t1*sr - N)/hop)):
        x = a[i*hop:i*hop+N] * w[:, None]
        F = np.fft.rfft(x, axis=0); flu, frd, bld, bru = F.T
        W = flu+frd+bld+bru; X = (flu+frd-bld-bru)*r3; Y = (flu-frd+bld-bru)*r3; Z = (flu-frd-bld+bru)*r3
        L = np.log(np.abs(W) + 1e-9)
        med = np.median(sliding_window_view(np.pad(L, pad, mode='edge'), 2*pad+1), axis=1)
        Wn = L - med
        comb = Wn[cand] + Wn[2*cand] + Wn[np.minimum(3*cand, len(Wn)-1)]
        j = cand[comb.argmax()]; score = comb.max()
        ks = np.array([j, 2*j]); ks = np.concatenate([ks-1, ks, ks+1])
        ix = (np.conj(W[ks])*X[ks]).real.sum(); iy = (np.conj(W[ks])*Y[ks]).real.sum(); iz = (np.conj(W[ks])*Z[ks]).real.sum()
        e = 0.5*(np.abs(W[ks])**2 + np.abs(X[ks])**2 + np.abs(Y[ks])**2 + np.abs(Z[ks])**2).sum()
        nrm = np.sqrt(ix*ix + iy*iy + iz*iz)
        rows.append((i*hop/sr, j*sr/N, score, np.degrees(np.arctan2(iy, ix)),
                     np.degrees(np.arcsin(iz/max(nrm, 1e-12))), nrm/max(e, 1e-12)))
    return np.array(rows)

if __name__ == '__main__':
    a, sr = read_wav24(sys.argv[1])
    t0 = float(sys.argv[2]) if len(sys.argv) > 2 else 0.0
    t1 = float(sys.argv[3]) if len(sys.argv) > 3 else len(a)/sr
    r = track(a, sr, t0, t1)
    thr = np.percentile(r[:, 2], 80)      # on a long file use a fixed threshold instead; 3.4 worked
    print('t_s   f0_Hz  az_deg  el_deg  score  direct   (frames with score > %.1f and direct > 0.35)' % thr)
    for t, f0, sc, az, el, d in r:
        if sc > thr and d > 0.35:
            print('%6.2f %6.0f %7.0f %7.0f %6.1f %7.2f' % (t, f0, az, el, sc, d))
