# 按照进程ID过滤
top -b -n 150 -d 1 -p 9491 | awk -v c=$(nproc) '$1==9491 { v=$9; n++; s+=v; if(v>max)max=v }
  END { if(n) printf "avg=%.2f%%  max=%.2f%%  |  /%d核: avg=%.2f%%  max=%.2f%%\n", s/n, max, c, s/n/c, max/c }'


top -b -n 10 -d 1 | awk -v c=$(nproc) '
/^%Cpu/ {
    id=$8+0;
    cpu=100-id;
    n++; s+=cpu;
    if(cpu>max)max=cpu
}
END {
    if(n) printf "avg=%.2f%%  max=%.2f%%  |  /%d核: avg=%.2f%%  max=%.2f%%\n", s/n, max, c, s/n/c, max/c
}'