#!/bin/bash
# 使用方式: ./cpu_collect.sh <进程ID>
# 功能：统计进程ID的CPU、MEM使用情况

PID=$1
if [ -z "$PID" ]; then
  echo "用法: $0 <进程ID>"
  exit 1
fi


top -b -n 30 -d 1 -p "$PID" | awk -v pid="$PID" -v c=$(nproc) '$1==pid { v=$9; n++; s+=v; if(v>max)max=v }
  END { if(n) printf "avg=%.2f%%  max=%.2f%%  |  /%d核: avg=%.2f%%  max=%.2f%%\n", s/n, max, c, s/n/c, max/c }'

# 统计内存使用情况
top -b -n 30 -d 1 -p "$PID" \
| awk -v pid="$PID" '$1==pid {
        m=$10; r=$6;          # m=%MEM(第10列), r=RES物理内存(第6列)
        n++;                  # 采样计数
        sm+=m; sr+=r;         # 累加求和
        if(m>maxm)maxm=m;     # 最大内存百分比
        if(r>maxr)maxr=r      # 最大物理内存
      }
      END {
        if(n) printf "内存百分比: avg=%.2f%%  max=%.2f%%  |  物理内存(RES): avg=%.0fKB (%.2fMB)  max=%.0fKB (%.2fMB)\n",
               sm/n, maxm, sr/n, (sr/n)/1024, maxr, maxr/1024
      }'