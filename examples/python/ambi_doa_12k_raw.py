"""Direction of arrival from the Zoom H3-VR A-format recording.
Input : 4-channel float32 raw at 12 kHz, capsule order FLU, FRD, BLD, BRU (mic upright).
Output: ambi_points.npz  (one row per kept time-frequency bin)
Method: A->B by sum and difference; active intensity Re(conj(W) * [X,Y,Z]) per STFT bin,
smoothed over 3 frames; keep bins that stand above that bin's median level and are 'direct'
(intensity close to energy, i.e. one plane wave rather than diffuse sound).
Axes: X = mic front, Y = mic left, Z = up. No range is measured: only direction.
"""
import sys, numpy as np
src = sys.argv[1]; out = sys.argv[2]
SR=12000; N=1024; HOP=1200            # 10 frames per second, 11.7 Hz bins
FLO,FHI=600.0,5600.0
a = np.memmap(src, dtype='<f4', mode='r').reshape(-1,4)
nfr = (len(a)-N)//HOP
win = np.hanning(N).astype('f4')
k0=int(FLO*N/SR); k1=int(FHI*N/SR); nb=k1-k0
freqs = (np.arange(k0,k1)*SR/N).astype('f4')
W=np.empty((nfr,nb),'c8'); X=np.empty_like(W); Y=np.empty_like(W); Z=np.empty_like(W)
CH=2000
for s in range(0,nfr,CH):
    e=min(nfr,s+CH)
    idx = (np.arange(s,e)*HOP)[:,None]+np.arange(N)[None,:]
    blk = np.asarray(a[idx.min():idx.max()+1])
    fr = blk[idx-idx.min()]*win[None,:,None]             # frames, N, 4
    F = np.fft.rfft(fr,axis=1)[:,k0:k1,:]
    flu,frd,bld,bru = F[...,0],F[...,1],F[...,2],F[...,3]
    r3=np.sqrt(3.0)
    W[s:e]=flu+frd+bld+bru
    X[s:e]=(flu+frd-bld-bru)*r3
    Y[s:e]=(flu-frd+bld-bru)*r3
    Z[s:e]=(flu-frd-bld+bru)*r3
def sm(v):                                              # 3-frame running mean in time
    o=v.copy(); o[1:]+=v[:-1]; o[:-1]+=v[1:]; return o/3
Ix=sm((np.conj(W)*X).real); Iy=sm((np.conj(W)*Y).real); Iz=sm((np.conj(W)*Z).real)
Pw = np.abs(W)**2
E = sm(0.5*(Pw+np.abs(X)**2+np.abs(Y)**2+np.abs(Z)**2))
In = np.sqrt(Ix**2+Iy**2+Iz**2)
direct = In/np.maximum(E,1e-30)
med = np.median(Pw,axis=0)
snr = 10*np.log10(np.maximum(sm(Pw),1e-30)/np.maximum(med,1e-30))
lvl = 10*np.log10(np.maximum(sm(Pw),1e-30))
keep = (snr>float(sys.argv[3])) & (direct>float(sys.argv[4]))
# at most TOP bins per frame, strongest first
TOP=int(sys.argv[5]); rows=[]
for i in range(nfr):
    j=np.nonzero(keep[i])[0]
    if len(j)>TOP: j=j[np.argsort(lvl[i,j])[-TOP:]]
    if len(j): rows.append(np.stack([np.full(len(j),i),j],1))
rc=np.concatenate(rows); i=rc[:,0]; j=rc[:,1]
ux=Ix[i,j]/In[i,j]; uy=Iy[i,j]/In[i,j]; uz=Iz[i,j]/In[i,j]
np.savez(out, t=(i*HOP+N/2)/SR, f=freqs[j], ux=ux,uy=uy,uz=uz, lvl=lvl[i,j], snr=snr[i,j], direct=direct[i,j],
         frame_dt=HOP/SR, dur=len(a)/SR)
print('frames',nfr,'bins',nb,'kept',len(i),'of',keep.sum())
print('direct pct', np.percentile(direct,[10,50,90,99]).round(3))
# quick look: per minute counts and mean direction in the craft band 900-2200 Hz
az=np.degrees(np.arctan2(uy,ux)); el=np.degrees(np.arcsin(np.clip(uz,-1,1)))
t=(i*HOP)/SR; f=freqs[j]
for m in range(0,int(t.max()//60)+1):
    q=(t>=m*60)&(t<m*60+60)
    c=q&(f>900)&(f<2200); b=q&(f>=2200)
    def d(mask):
        if mask.sum()<5: return '   -   '
        return 'az%5.0f el%4.0f'%(np.degrees(np.arctan2(uy[mask].mean(),ux[mask].mean())), np.degrees(np.arcsin(np.clip(uz[mask].mean()/max(1e-9,np.sqrt(ux[mask].mean()**2+uy[mask].mean()**2+uz[mask].mean()**2)),-1,1))))
    print('%2d min  low n=%5d %s | high n=%5d %s'%(m,c.sum(),d(c),b.sum(),d(b)))
